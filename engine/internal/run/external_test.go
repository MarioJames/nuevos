package run

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/llm"
	"github.com/MarioJames/nuevos/platform/llm/anthropic"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

// scriptedExternal serves whole turns from a queue, in order.
type scriptedExternal struct {
	mu      sync.Mutex
	scripts [][]module.ExternalEvent
	turns   map[string][]module.ExternalEvent
	begins  []module.ExternalTurn
}

func (f *scriptedExternal) Programs() []module.ExternalProgram { return nil }

func (f *scriptedExternal) Begin(_ context.Context, _ server.Identity, id string, turn module.ExternalTurn) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.begins = append(f.begins, turn)
	if f.turns == nil {
		f.turns = map[string][]module.ExternalEvent{}
	}
	if _, ok := f.turns[id]; ok {
		return nil
	}
	var script []module.ExternalEvent
	if len(f.scripts) > 0 {
		script, f.scripts = f.scripts[0], f.scripts[1:]
	}
	f.turns[id] = script
	return nil
}

func (f *scriptedExternal) Events(_ context.Context, _ server.Identity, id string, after int64, _ time.Duration) ([]module.ExternalEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []module.ExternalEvent
	for _, ev := range f.turns[id] {
		if ev.Seq > after {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (f *scriptedExternal) Decide(context.Context, server.Identity, string, string, bool) error {
	return nil
}

func (f *scriptedExternal) Cancel(context.Context, server.Identity, string) error { return nil }

// With auth api the run records the tokens the relay counted, not the ones
// the program reports, and only the growth since the last turn.
func TestExternalAPIUsageComesFromRelay(t *testing.T) {
	fake := &scriptedExternal{scripts: [][]module.ExternalEvent{
		{{Seq: 1, Type: module.ExternalText, Text: "one"}, {Seq: 2, Type: module.ExternalDone, Text: "one", InputTokens: 999}},
		{{Seq: 1, Type: module.ExternalDone, Text: "two", InputTokens: 888}},
	}}
	offers := &module.Offers{}
	offers.Add(fake)
	st, err := store.Open(context.Background(), testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var factsMu sync.Mutex
	var facts []module.RunStatus
	st.Publish = func(_ context.Context, _ pgx.Tx, _ string, s module.RunStatus) error {
		factsMu.Lock()
		defer factsMu.Unlock()
		facts = append(facts, s)
		return nil
	}
	e := NewEngine(st, Options{
		Models:  map[string]llm.Model{"anthm": {Protocol: anthropic.Messages{}, BaseURL: "http://127.0.0.1:1", APIKey: "k", Name: "anthm"}},
		Default: "anthm",
		Offers:  offers,
	})
	defer e.Close(context.Background())
	relayCalls := 0
	e.relayForFn = func(context.Context, string, Config) (*module.ExternalRelay, error) {
		return &module.ExternalRelay{BaseURL: "/v1/runs/relay/anthropic", Token: "tok", Model: "anthm", Protocol: "anthropic"}, nil
	}
	e.relayUsageFn = func(context.Context, string) (store.Usage, error) {
		relayCalls++
		if relayCalls == 1 {
			return store.Usage{InputTokens: 100, CachedTokens: 10, OutputTokens: 20}, nil
		}
		return store.Usage{InputTokens: 150, CachedTokens: 15, OutputTokens: 35}, nil
	}
	by := server.Identity{Tenant: "tenant-a", Subject: "ann"}
	cfg := Config{
		By:      by,
		Model:   "anthm",
		Approve: "changes",
		External: &External{
			Program: "claude-code", Device: "dev1", Dir: "/tmp/w",
			Auth: module.AuthAPI, Model: "anthm",
		},
		MaxTurns: 10,
	}
	id := NewID()
	if _, err := e.Create(context.Background(), id, cfg, nil, []Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	waitExternal(t, e, "tenant-a", id, Completed)
	fake.mu.Lock()
	begin := fake.begins[0]
	fake.mu.Unlock()
	if begin.Auth != module.AuthAPI || begin.Relay == nil || begin.Relay.Token != "tok" || !begin.Ask {
		t.Fatalf("begin turn: %+v", begin)
	}
	v, err := e.View(context.Background(), "tenant-a", id)
	if err != nil {
		t.Fatal(err)
	}
	if v.Usage != (store.Usage{InputTokens: 100, CachedTokens: 10, OutputTokens: 20}) {
		t.Fatalf("usage after first turn: %+v, want the relay counters", v.Usage)
	}
	factsMu.Lock()
	var completed *module.RunStatus
	for i := range facts {
		if facts[i].Status == string(Completed) {
			completed = &facts[i]
		}
	}
	factsMu.Unlock()
	if completed == nil || completed.Model != "anthm" || completed.InputTokens != 100 || completed.CachedTokens != 10 || completed.OutputTokens != 20 {
		t.Fatalf("runs.status fact for the completed turn: %+v", completed)
	}
	if _, _, err := e.Input(context.Background(), "tenant-a", id, Input{Message: "again"}); err != nil {
		t.Fatal(err)
	}
	waitExternal(t, e, "tenant-a", id, Completed)
	v, err = e.View(context.Background(), "tenant-a", id)
	if err != nil {
		t.Fatal(err)
	}
	if v.Usage != (store.Usage{InputTokens: 150, CachedTokens: 15, OutputTokens: 35}) || v.Output != "two" {
		t.Fatalf("usage after second turn: %+v output %q", v.Usage, v.Output)
	}
}

// A failed external turn stores the device's or program's message once; the
// external_<code> error code already names the kind.
func TestExternalErrorKeepsTheProgramMessageOnce(t *testing.T) {
	deviceMessage := "the device is offline; start nuevos-device on it to run the program there"
	fake := &scriptedExternal{scripts: [][]module.ExternalEvent{
		{{Seq: 1, Type: module.ExternalError, Code: module.ExternalOffline, Message: deviceMessage}},
		{{Seq: 1, Type: module.ExternalError, Code: module.ExternalOffline}},
	}}
	offers := &module.Offers{}
	offers.Add(fake)
	st, err := store.Open(context.Background(), testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e := NewEngine(st, Options{Offers: offers})
	defer e.Close(context.Background())
	by := server.Identity{Tenant: "tenant-a", Subject: "ann"}
	cfg := Config{
		By:    by,
		Model: "claude-code",
		External: &External{
			Program: "claude-code", Device: "dev1", Dir: "/tmp/w", Auth: module.AuthSubscription,
		},
		MaxTurns: 10,
	}
	for i, tc := range []struct{ name, message, contains string }{
		{"device message", deviceMessage, deviceMessage},
		{"fallback", "the device is offline", "nuevos-device run"},
	} {
		id := NewID()
		if _, err := e.Create(context.Background(), id, cfg, nil, []Message{{Role: "user", Content: "hi"}}); err != nil {
			t.Fatal(err)
		}
		waitExternal(t, e, "tenant-a", id, Failed)
		v, err := e.View(context.Background(), "tenant-a", id)
		if err != nil {
			t.Fatal(err)
		}
		if v.Error == nil || v.Error.Code != "external_offline" || !strings.Contains(v.Error.Message, tc.contains) {
			t.Errorf("%s: error %+v, want external_offline containing %q", tc.name, v.Error, tc.contains)
		}
		if i == 0 && v.Error != nil && v.Error.Message != tc.message {
			t.Errorf("device message stored as %q, want %q once", v.Error.Message, tc.message)
		}
	}
}

func waitExternal(t *testing.T, e *Engine, tenant, id string, want Status) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		v, err := e.View(context.Background(), tenant, id)
		if err == nil && v.Status == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	v, _ := e.View(context.Background(), tenant, id)
	t.Fatalf("run is %s (%+v), want %s", v.Status, v.Error, want)
}
