package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/api"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/llm"
	"github.com/MarioJames/nuevos/platform/llm/anthropic"
	"github.com/MarioJames/nuevos/platform/llm/responses"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

// fakeExternal is a scripted module.External. Begin pops the next scripted
// turn, Events returns its events after the given sequence, and holdAfter
// truncates what is returned while an instance is stopped in a test.
type fakeExternal struct {
	mu         sync.Mutex
	programs   []module.ExternalProgram
	scripts    [][]module.ExternalEvent
	turns      map[string][]module.ExternalEvent
	begins     []fakeBegin
	decides    []fakeDecide
	cancels    []string
	eventAfter []int64
	holdAfter  int64
}

func defaultFakePrograms() []module.ExternalProgram {
	return []module.ExternalProgram{
		{Name: "claude-code", Title: "Claude Code", Auth: []string{module.AuthSubscription, module.AuthAPI}, Protocols: []string{"anthropic"}, Asks: true},
		{Name: "codex", Title: "Codex", Auth: []string{module.AuthSubscription, module.AuthAPI}, Protocols: []string{"responses"}, Asks: true},
		{Name: "opencode", Title: "OpenCode", Auth: []string{module.AuthSubscription, module.AuthAPI}, Protocols: []string{"anthropic", "chat", "responses"}, Asks: true},
		{Name: "antigravity", Title: "Antigravity", Auth: []string{module.AuthSubscription}, Protocols: []string{}, Asks: false},
	}
}

type fakeBegin struct {
	id   string
	turn module.ExternalTurn
}

type fakeDecide struct {
	id, request string
	allow       bool
}

func newFakeExternal(scripts ...[]module.ExternalEvent) *fakeExternal {
	f := &fakeExternal{programs: defaultFakePrograms(), turns: map[string][]module.ExternalEvent{}}
	f.scripts = append(f.scripts, scripts...)
	return f
}

func (f *fakeExternal) Programs() []module.ExternalProgram {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]module.ExternalProgram(nil), f.programs...)
}

func (f *fakeExternal) addScript(events ...module.ExternalEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts = append(f.scripts, events)
}

func (f *fakeExternal) Begin(_ context.Context, _ server.Identity, id string, turn module.ExternalTurn) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.begins = append(f.begins, fakeBegin{id, turn})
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

func (f *fakeExternal) Events(ctx context.Context, _ server.Identity, id string, after int64, _ time.Duration) ([]module.ExternalEvent, error) {
	f.mu.Lock()
	f.eventAfter = append(f.eventAfter, after)
	var out []module.ExternalEvent
	for _, ev := range f.turns[id] {
		if ev.Seq > after && (f.holdAfter == 0 || ev.Seq <= f.holdAfter) {
			out = append(out, ev)
		}
	}
	f.mu.Unlock()
	if len(out) > 0 {
		return out, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Millisecond):
		return nil, nil
	}
}

func (f *fakeExternal) Decide(_ context.Context, _ server.Identity, id, request string, allow bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decides = append(f.decides, fakeDecide{id, request, allow})
	return nil
}

func (f *fakeExternal) Cancel(_ context.Context, _ server.Identity, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, id)
	return nil
}

func (f *fakeExternal) beginList() []fakeBegin {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeBegin(nil), f.begins...)
}

func (f *fakeExternal) decideList() []fakeDecide {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeDecide(nil), f.decides...)
}

func (f *fakeExternal) cancelList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cancels...)
}

func (f *fakeExternal) afters() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int64(nil), f.eventAfter...)
}

func (f *fakeExternal) setHold(n int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holdAfter = n
}

// newExternalInstance starts one instance whose models speak the three
// protocols a program can use, with the given offers shared with the engine.
func newExternalInstance(t *testing.T, dbURL string, offers *module.Offers) client {
	t.Helper()
	st, err := store.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	m := newFakeModel(t)
	who := server.New("test", server.Backend(key))
	opts := run.Options{
		Models: map[string]llm.Model{
			"chatm": {Protocol: llm.Chat{}, BaseURL: m.URL, APIKey: "k", Name: "chat-up"},
			"anthm": {Protocol: anthropic.Messages{}, BaseURL: m.URL, APIKey: "k", Name: "anth-up"},
			"respm": {Protocol: responses.Responses{}, BaseURL: m.URL, APIKey: "k", Name: "resp-up"},
		},
		Default: "chatm",
		Rights:  who.Rights,
		Offers:  offers,
	}
	srv := httptest.NewUnstartedServer(nil)
	engine := run.NewEngine(st, opts)
	srv.Config.Handler = api.New(st, engine, who, offers)
	srv.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		engine.Close(ctx)
		srv.Close()
		st.Close()
	})
	return client{t, srv.URL, "tenant-a", engine, st}
}

func extClient(t *testing.T, fake *fakeExternal) client {
	t.Helper()
	offers := &module.Offers{}
	offers.Add(fake)
	return newExternalInstance(t, testdb.New(t), offers)
}

const extSub = `"external":{"program":"claude-code","device":"dev1","dir":"/tmp/work","auth":"subscription"}`

func extCreate(c client, extra string) string {
	c.t.Helper()
	return c.create(`{"messages":[{"role":"user","content":"hi"}],` + extSub + extra + `}`)
}

func txt(seq int64, s string) module.ExternalEvent {
	return module.ExternalEvent{Seq: seq, Type: module.ExternalText, Text: s}
}

func toolEv(seq int64, id, name, input string) module.ExternalEvent {
	return module.ExternalEvent{Seq: seq, Type: module.ExternalTool, ID: id, Name: name, Input: input}
}

func resultEv(seq int64, id, out string, failed bool) module.ExternalEvent {
	return module.ExternalEvent{Seq: seq, Type: module.ExternalResult, ID: id, Output: out, Failed: failed}
}

func doneEv(seq int64, s string, in, cached, out int64) module.ExternalEvent {
	return module.ExternalEvent{Seq: seq, Type: module.ExternalDone, Text: s, InputTokens: in, CachedTokens: cached, OutputTokens: out}
}

func eventTypesOf(events []sse) string {
	var out []string
	for _, e := range events {
		out = append(out, e.event)
	}
	return strings.Join(out, " ")
}

func TestExternalTurnStreamsAndStoresEvents(t *testing.T) {
	fake := newFakeExternal([]module.ExternalEvent{
		txt(1, "Hel"), txt(2, "lo"),
		toolEv(3, "c1", "Bash", `{"command":"ls"}`),
		resultEv(4, "c1", "file.txt", false),
		{Seq: 5, Type: module.ExternalSession, Session: "sess1"},
		txt(6, "All done"),
		doneEv(7, "All done (again)", 10, 2, 5),
	})
	c := extClient(t, fake)
	code, b := c.do("POST", "/v1/runs", `{"stream":true,"approve":"changes","messages":[{"role":"user","content":"hi"}],`+extSub+`}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, b)
	}
	live := parseSSE(b)
	var deltas []string
	var ref struct{ ID string }
	for _, e := range live {
		if e.event == "run" {
			_ = json.Unmarshal([]byte(e.data), &ref)
		}
		if e.event == "delta" {
			var d struct{ Text string }
			_ = json.Unmarshal([]byte(e.data), &d)
			deltas = append(deltas, d.Text)
		}
	}
	if ref.ID == "" || strings.Join(deltas, "") != "HelloAll done" {
		t.Fatalf("stream id=%q deltas=%q: %s", ref.ID, deltas, b)
	}
	v := c.waitFor(ref.ID, run.Completed)
	if v.Model != "claude-code" || v.Output != "All done" || v.Usage != (store.Usage{InputTokens: 10, CachedTokens: 2, OutputTokens: 5}) {
		t.Fatalf("view: %+v", v)
	}
	events := c.events(ref.ID)
	if got := eventTypesOf(events); got != "user status external assistant tool session assistant status" {
		t.Fatalf("events: %s", got)
	}
	var first struct {
		Content   string `json:"content"`
		ToolCalls []struct {
			ID, Name, Arguments string
		} `json:"tool_calls"`
	}
	for _, e := range events {
		if e.event == "assistant" {
			_ = json.Unmarshal([]byte(e.data), &first)
			break
		}
	}
	if first.Content != "Hello" || len(first.ToolCalls) != 1 || first.ToolCalls[0].ID != "c1" ||
		first.ToolCalls[0].Name != "Bash" || first.ToolCalls[0].Arguments != `{"command":"ls"}` {
		t.Fatalf("tool assistant: %+v", first)
	}
	begins := fake.beginList()
	if len(begins) != 1 || begins[0].turn.Program != "claude-code" || begins[0].turn.Device != "dev1" ||
		begins[0].turn.Dir != "/tmp/work" || begins[0].turn.Message != "hi" || !begins[0].turn.Ask ||
		begins[0].turn.Session != "" || begins[0].turn.Auth != "subscription" || begins[0].turn.Relay != nil {
		t.Fatalf("begin: %+v", begins)
	}

	// The next message continues the same program session.
	fake.addScript(txt(1, "second"), doneEv(2, "second", 1, 0, 1))
	c.input(ref.ID, `{"message":"again"}`, http.StatusAccepted)
	if v := c.waitFor(ref.ID, run.Completed); v.Output != "second" {
		t.Fatalf("second view: %+v", v)
	}
	begins = fake.beginList()
	if len(begins) != 2 || begins[1].turn.Session != "sess1" || begins[1].turn.Message != "again" {
		t.Fatalf("second begin: %+v", begins)
	}
	var userSeqs []string
	for _, e := range c.events(ref.ID) {
		if e.event == "user" {
			userSeqs = append(userSeqs, e.id)
		}
	}
	if len(userSeqs) != 2 || begins[1].id != fmt.Sprintf("%s:%s", ref.ID, userSeqs[1]) {
		t.Fatalf("second turn id %q, user seqs %v", begins[1].id, userSeqs)
	}
}

func TestExternalPermissionWaitsForDecision(t *testing.T) {
	fake := newFakeExternal([]module.ExternalEvent{
		{Seq: 1, Type: module.ExternalPermission, ID: "c9", Name: "Bash", Input: `{"command":"rm x"}`, Request: "req1"},
		resultEv(2, "c9", "removed", false),
		doneEv(3, "ok", 3, 0, 2),
	})
	c := extClient(t, fake)
	id := extCreate(c, `,"approve":"changes"`)
	v := c.waitFor(id, run.Waiting)
	if len(v.PendingApprovals) != 1 || v.PendingApprovals[0].ID != "c9" || v.PendingApprovals[0].Name != "Bash" ||
		v.PendingApprovals[0].Arguments != `{"command":"rm x"}` || len(v.PendingToolCalls) != 0 {
		t.Fatalf("waiting view: %+v", v)
	}
	c.input(id, `{"approvals":[{"call_id":"nope","approved":true}]}`, http.StatusConflict)
	if code, b := c.do("POST", "/v1/runs/"+id+"/input", `{"approvals":[{"call_id":"c9","approved":true}]}`); code != http.StatusAccepted || !strings.Contains(string(b), `"status":"running"`) {
		t.Fatalf("approve: %d %s", code, b)
	}
	turnID := fake.beginList()[0].id
	if got := fake.decideList(); len(got) != 1 || got[0] != (fakeDecide{turnID, "req1", true}) {
		t.Fatalf("decides: %+v", got)
	}
	if v := c.waitFor(id, run.Completed); v.Output != "ok" || len(v.PendingApprovals) != 0 {
		t.Fatalf("completed: %+v", v)
	}
	if got := eventTypesOf(c.events(id)); got != "user status external assistant permission status approval status tool assistant status" {
		t.Fatalf("events: %s", got)
	}
	// A second decision on the settled call counts for nothing.
	c.input(id, `{"approvals":[{"call_id":"c9","approved":true}]}`, http.StatusConflict)
	if len(fake.decideList()) != 1 {
		t.Fatalf("decides after repeat: %+v", fake.decideList())
	}
}

func TestExternalMessageWhileWaitingForApproval(t *testing.T) {
	fake := newFakeExternal([]module.ExternalEvent{
		{Seq: 1, Type: module.ExternalPermission, ID: "c1", Name: "Bash", Input: `{}`, Request: "req1"},
		doneEv(2, "first", 1, 0, 1),
	})
	c := extClient(t, fake)
	id := extCreate(c, `,"approve":"changes"`)
	c.waitFor(id, run.Waiting)
	fake.addScript(doneEv(1, "second", 1, 0, 1))
	if code, b := c.do("POST", "/v1/runs/"+id+"/input", `{"message":"after"}`); code != http.StatusAccepted || !strings.Contains(string(b), `"status":"waiting"`) {
		t.Fatalf("message while waiting: %d %s", code, b)
	}
	c.input(id, `{"approvals":[{"call_id":"c1","approved":true}]}`, http.StatusAccepted)
	if v := c.waitFor(id, run.Completed); v.Output != "second" {
		t.Fatalf("view after both turns: %+v", v)
	}
	begins := fake.beginList()
	if len(begins) != 2 || begins[1].turn.Message != "after" {
		t.Fatalf("begins: %+v", begins)
	}
}

func TestExternalDeclinedPermission(t *testing.T) {
	fake := newFakeExternal([]module.ExternalEvent{
		toolEv(1, "c1", "Edit", `{"path":"a.txt"}`),
		{Seq: 2, Type: module.ExternalPermission, ID: "c1", Name: "Edit", Input: `{"path":"a.txt"}`, Request: "req9"},
		resultEv(3, "c1", "the user said no", true),
		doneEv(4, "stopped there", 2, 0, 1),
	})
	c := extClient(t, fake)
	id := extCreate(c, `,"approve":"changes"`)
	v := c.waitFor(id, run.Waiting)
	if fmt.Sprint(approvals(v)) != "[c1]" {
		t.Fatalf("waiting: %+v", v)
	}
	c.input(id, `{"approvals":[{"call_id":"c1","approved":false}]}`, http.StatusAccepted)
	turnID := fake.beginList()[0].id
	if got := fake.decideList(); len(got) != 1 || got[0] != (fakeDecide{turnID, "req9", false}) {
		t.Fatalf("decides: %+v", got)
	}
	c.waitFor(id, run.Completed)
	// The step was stored once, by its tool event, and its failed result
	// reads as a failed step.
	toolSteps := 0
	for _, e := range c.events(id) {
		if e.event == "assistant" && strings.Contains(e.data, `"id":"c1"`) {
			toolSteps++
		}
		if e.event == "tool" && !strings.HasPrefix(e.data, `{"content":"Error: `) && strings.Contains(e.data, "c1") {
			t.Fatalf("failed result not marked: %s", e.data)
		}
	}
	if toolSteps != 1 {
		t.Fatalf("stored tool steps for c1: %d", toolSteps)
	}
}

func TestExternalTakeoverContinuesWithoutSecondBegin(t *testing.T) {
	fake := newFakeExternal([]module.ExternalEvent{
		txt(1, "Hel"),
		toolEv(2, "c1", "Bash", `{"command":"ls"}`),
		{Seq: 3, Type: module.ExternalSession, Session: "sess9"},
		resultEv(4, "c1", "file.txt", false),
		doneEv(5, "finished", 4, 0, 3),
	})
	fake.setHold(2)
	offersA, offersB := &module.Offers{}, &module.Offers{}
	offersA.Add(fake)
	offersB.Add(fake)
	dbURL := testdb.New(t)
	a := newExternalInstance(t, dbURL, offersA)
	b := newExternalInstance(t, dbURL, offersB)
	id := extCreate(a, "")
	until(t, "the tool step is stored", func() bool {
		evs, err := a.store.Events(context.Background(), id, 0)
		if err != nil {
			return false
		}
		for _, ev := range evs {
			if ev.Type == "assistant" {
				return true
			}
		}
		return false
	})
	a.stop()
	fake.setHold(0)
	if v := b.waitFor(id, run.Completed); v.Output != "finished" {
		t.Fatalf("after takeover: %+v", v)
	}
	if got := fake.beginList(); len(got) != 1 {
		t.Fatalf("begins: %+v, want one", got)
	}
	seenCheckpoint := false
	for _, after := range fake.afters() {
		if after == 2 {
			seenCheckpoint = true
		}
		if seenCheckpoint && after == 0 {
			t.Fatalf("events were read from the start again: %v", fake.afters())
		}
	}
	steps := 0
	for _, e := range b.events(id) {
		if e.event == "assistant" && strings.Contains(e.data, `"id":"c1"`) {
			steps++
		}
	}
	if steps != 1 {
		t.Fatalf("stored tool steps after takeover: %d", steps)
	}

	// The next message on the new instance continues the program session
	// that the first instance stored.
	fake.addScript(doneEv(1, "again-output", 1, 0, 1))
	b.input(id, `{"message":"more"}`, http.StatusAccepted)
	if v := b.waitFor(id, run.Completed); v.Output != "again-output" {
		t.Fatalf("second turn after takeover: %+v", v)
	}
	begins := fake.beginList()
	if len(begins) != 2 || begins[1].turn.Session != "sess9" || begins[1].turn.Message != "more" {
		t.Fatalf("begins after takeover: %+v", begins)
	}
}

func TestExternalCancelStopsTheTurn(t *testing.T) {
	fake := newFakeExternal([]module.ExternalEvent{txt(1, "working")})
	c := extClient(t, fake)
	id := extCreate(c, "")
	until(t, "the turn begins", func() bool { return len(fake.beginList()) == 1 })
	c.cancel(id, run.Cancelled)
	if got := fake.cancelList(); len(got) != 1 || got[0] != fake.beginList()[0].id {
		t.Fatalf("cancels: %v", got)
	}
}

func TestExternalCancelWhileWaitingForApproval(t *testing.T) {
	fake := newFakeExternal([]module.ExternalEvent{
		{Seq: 1, Type: module.ExternalPermission, ID: "c1", Name: "Bash", Input: `{}`, Request: "req1"},
	})
	c := extClient(t, fake)
	id := extCreate(c, `,"approve":"changes"`)
	c.waitFor(id, run.Waiting)
	c.cancel(id, run.Cancelled)
	if got := fake.cancelList(); len(got) != 1 || got[0] != fake.beginList()[0].id {
		t.Fatalf("cancels: %v", got)
	}
	if len(fake.decideList()) != 0 {
		t.Fatalf("decides: %+v", fake.decideList())
	}
}

func TestExternalErrorMapping(t *testing.T) {
	fake := newFakeExternal()
	c := extClient(t, fake)
	cases := []struct {
		name           string
		events         []module.ExternalEvent
		status         run.Status
		code, contains string
	}{
		{"offline", []module.ExternalEvent{{Seq: 1, Type: module.ExternalError, Code: "offline"}}, run.Failed, "external_offline", "nuevos-device run"},
		{"not installed", []module.ExternalEvent{{Seq: 1, Type: module.ExternalError, Code: "not_installed", Message: "install claude-code first"}}, run.Failed, "external_not_installed", "install claude-code first"},
		{"failed", []module.ExternalEvent{{Seq: 1, Type: module.ExternalError, Code: "failed", Message: "boom"}}, run.Failed, "external_failed", "boom"},
		{"cancelled", []module.ExternalEvent{{Seq: 1, Type: module.ExternalError, Code: "cancelled"}}, run.Cancelled, "", ""},
	}
	for _, tc := range cases {
		fake.addScript(tc.events...)
		id := extCreate(c, "")
		v := c.waitFor(id, tc.status)
		if tc.code != "" && (v.Error == nil || v.Error.Code != tc.code || !strings.Contains(v.Error.Message, tc.contains)) {
			t.Errorf("%s: error %+v, want %s containing %q", tc.name, v.Error, tc.code, tc.contains)
		}
		if tc.code == "" && v.Error != nil {
			t.Errorf("%s: error %+v, want none", tc.name, v.Error)
		}
	}
}

func TestExternalValidation(t *testing.T) {
	fake := newFakeExternal()
	c := extClient(t, fake)
	msg := `"messages":[{"role":"user","content":"hi"}]`
	ext := func(s string) string { return `"external":` + s }
	sub := ext(`{"program":"claude-code","device":"dev1","dir":"/tmp/w","auth":"subscription"}`)
	cases := []struct{ name, body, want string }{
		{"unknown program", `{` + msg + `,` + ext(`{"program":"emacs","device":"d","dir":"/w","auth":"subscription"}`) + `}`, `external.program \"emacs\" is not one of claude-code, codex, opencode, antigravity`},
		{"device empty", `{` + msg + `,` + ext(`{"program":"codex","device":"","dir":"/w","auth":"subscription"}`) + `}`, "external.device"},
		{"dir empty", `{` + msg + `,` + ext(`{"program":"codex","device":"d","dir":"  ","auth":"subscription"}`) + `}`, "external.dir"},
		{"auth unknown", `{` + msg + `,` + ext(`{"program":"codex","device":"d","dir":"/w","auth":"oauth"}`) + `}`, "external.auth"},
		{"antigravity api", `{` + msg + `,` + ext(`{"program":"antigravity","device":"d","dir":"/w","auth":"api","model":"anthm"}`) + `}`, "external.auth: Antigravity only supports subscription"},
		{"api without model", `{` + msg + `,` + ext(`{"program":"claude-code","device":"d","dir":"/w","auth":"api"}`) + `}`, "external.model is required"},
		{"api unknown model", `{` + msg + `,` + ext(`{"program":"claude-code","device":"d","dir":"/w","auth":"api","model":"nope"}`) + `}`, "is not configured"},
		{"claude needs anthropic", `{` + msg + `,` + ext(`{"program":"claude-code","device":"d","dir":"/w","auth":"api","model":"chatm"}`) + `}`, `external.model \"chatm\" uses chat, but claude-code needs anthropic`},
		{"codex needs responses", `{` + msg + `,` + ext(`{"program":"codex","device":"d","dir":"/w","auth":"api","model":"anthm"}`) + `}`, `external.model \"anthm\" uses anthropic, but codex needs responses`},
		{"subscription with model", `{` + msg + `,` + ext(`{"program":"codex","device":"d","dir":"/w","auth":"subscription","model":"respm"}`) + `}`, "only for auth api"},
		{"with tools", `{` + msg + `,"tools":[{"name":"t","parameters":{"type":"object"}}],` + sub + `}`, "takes no tools"},
		{"with toolsets", `{` + msg + `,"toolsets":{"runs":{}},` + sub + `}`, "takes no tools"},
		{"with system", `{` + msg + `,"system":"be brief",` + sub + `}`, "takes no tools"},
		{"with effort", `{` + msg + `,"effort":"high",` + sub + `}`, "takes no tools"},
		{"with approve tools", `{` + msg + `,"approve_tools":["runs__ask"],` + sub + `}`, "takes no tools"},
		{"with files", `{"messages":[{"role":"user","content":"hi","files":["file_x"]}],` + sub + `}`, "cannot read attached files"},
	}
	for _, tc := range cases {
		code, b := c.do("POST", "/v1/runs", tc.body)
		if code != http.StatusBadRequest || !strings.Contains(string(b), tc.want) {
			t.Errorf("%s: %d %s, want 400 containing %q", tc.name, code, b, tc.want)
		}
	}
	if got := fake.beginList(); len(got) != 0 {
		t.Fatalf("refused runs began turns: %+v", got)
	}

	// Multiple declared protocols are joined with commas and "or" before the last.
	two := newFakeExternal()
	two.programs = []module.ExternalProgram{
		{Name: "custom", Title: "Custom", Auth: []string{module.AuthAPI}, Protocols: []string{"anthropic", "chat"}, Asks: true},
	}
	cTwo := extClient(t, two)
	if code, b := cTwo.do("POST", "/v1/runs", `{`+msg+`,`+ext(`{"program":"custom","device":"d","dir":"/w","auth":"api","model":"respm"}`)+`}`); code != http.StatusBadRequest || !strings.Contains(string(b), `external.model \"respm\" uses responses, but custom needs anthropic or chat`) {
		t.Errorf("multi protocol error: %d %s", code, b)
	}
	if code, b := cTwo.do("POST", "/v1/runs", `{`+msg+`,`+ext(`{"program":"custom","device":"d","dir":"/w","auth":"subscription"}`)+`}`); code != http.StatusBadRequest || !strings.Contains(string(b), "external.auth: Custom only supports api") {
		t.Errorf("auth not offered error: %d %s", code, b)
	}
	three := newFakeExternal()
	three.programs = []module.ExternalProgram{
		{Name: "custom3", Title: "Custom 3", Auth: []string{module.AuthAPI}, Protocols: []string{"anthropic", "chat", "other"}, Asks: true},
	}
	cThree := extClient(t, three)
	if code, b := cThree.do("POST", "/v1/runs", `{`+msg+`,`+ext(`{"program":"custom3","device":"d","dir":"/w","auth":"api","model":"respm"}`)+`}`); code != http.StatusBadRequest || !strings.Contains(string(b), `external.model \"respm\" uses responses, but custom3 needs anthropic, chat or other`) {
		t.Errorf("three protocol error: %d %s", code, b)
	}

	// Fitting combinations for all four programs are accepted and reach the device.
	for _, tc := range []struct{ name, body string }{
		{"claude subscription", `{` + msg + `,` + ext(`{"program":"claude-code","device":"d","dir":"/w","auth":"subscription"}`) + `}`},
		{"claude anthropic", `{` + msg + `,` + ext(`{"program":"claude-code","device":"d","dir":"/w","auth":"api","model":"anthm"}`) + `}`},
		{"codex subscription", `{` + msg + `,` + ext(`{"program":"codex","device":"d","dir":"/w","auth":"subscription"}`) + `}`},
		{"codex responses", `{` + msg + `,` + ext(`{"program":"codex","device":"d","dir":"/w","auth":"api","model":"respm"}`) + `}`},
		{"opencode subscription", `{` + msg + `,` + ext(`{"program":"opencode","device":"d","dir":"/w","auth":"subscription"}`) + `}`},
		{"opencode chat", `{` + msg + `,` + ext(`{"program":"opencode","device":"d","dir":"/w","auth":"api","model":"chatm"}`) + `}`},
		{"opencode anthropic", `{` + msg + `,` + ext(`{"program":"opencode","device":"d","dir":"/w","auth":"api","model":"anthm"}`) + `}`},
		{"opencode responses", `{` + msg + `,` + ext(`{"program":"opencode","device":"d","dir":"/w","auth":"api","model":"respm"}`) + `}`},
		{"antigravity subscription", `{` + msg + `,` + ext(`{"program":"antigravity","device":"d","dir":"/w","auth":"subscription"}`) + `}`},
	} {
		fake.addScript(doneEv(1, "ok", 1, 0, 1))
		code, b := c.do("POST", "/v1/runs", tc.body)
		if code != http.StatusCreated {
			t.Errorf("%s: %d %s, want created", tc.name, code, b)
		}
	}
}

func TestExternalWithoutOfferIsRejected(t *testing.T) {
	c := newExternalInstance(t, testdb.New(t), &module.Offers{})
	code, b := c.do("POST", "/v1/runs", `{"messages":[{"role":"user","content":"hi"}],`+extSub+`}`)
	if code != http.StatusBadRequest || !strings.Contains(string(b), "external agents are not available") {
		t.Fatalf("without offer: %d %s", code, b)
	}
}

type fakeAgents struct{ raw string }

func (a fakeAgents) Agent(context.Context, server.Identity, string) (json.RawMessage, error) {
	return json.RawMessage(a.raw), nil
}

func TestExternalFromAgentDropsItsModelAndTools(t *testing.T) {
	fake := newFakeExternal([]module.ExternalEvent{doneEv(1, "from agent", 1, 0, 1)})
	offers := &module.Offers{}
	offers.Add(fake)
	offers.Add(fakeAgents{`{"model":"chatm","system":"agent instructions","toolsets":{"runs":{}},"external":{"program":"claude-code","device":"dev1","dir":"/tmp/w","auth":"subscription"}}`})
	c := newExternalInstance(t, testdb.New(t), offers)
	id := c.create(`{"agent":"ext-agent","messages":[{"role":"user","content":"hi"}]}`)
	if v := c.waitFor(id, run.Completed); v.Model != "claude-code" || v.Output != "from agent" {
		t.Fatalf("view: %+v", v)
	}
}

func TestExternalInputWithFilesIsRejected(t *testing.T) {
	fake := newFakeExternal([]module.ExternalEvent{doneEv(1, "ok", 1, 0, 1)})
	c := extClient(t, fake)
	id := extCreate(c, "")
	c.waitFor(id, run.Completed)
	code, b := c.do("POST", "/v1/runs/"+id+"/input", `{"message":"see this","files":["file_x"]}`)
	if code != http.StatusBadRequest || !strings.Contains(string(b), "cannot read attached files") {
		t.Fatalf("input with files: %d %s", code, b)
	}
}

func TestExternalCheckViaRunner(t *testing.T) {
	offers := &module.Offers{}
	offers.Add(newFakeExternal())
	newExternalInstance(t, testdb.New(t), offers)
	runner, ok := module.Find[module.Runner](offers)
	if !ok {
		t.Fatal("engine did not offer module.Runner")
	}
	by := server.Identity{Tenant: "tenant-a"}
	for _, tc := range []struct{ name, req, want string }{
		{"unknown program", `{"external":{"program":"emacs","device":"d","dir":"/w","auth":"subscription"},"messages":[{"role":"user","content":"check"}]}`, `external.program "emacs" is not one of claude-code, codex, opencode, antigravity`},
		{"antigravity api", `{"external":{"program":"antigravity","device":"d","dir":"/w","auth":"api","model":"anthm"},"messages":[{"role":"user","content":"check"}]}`, "external.auth: Antigravity only supports subscription"},
		{"wrong wire format", `{"external":{"program":"claude-code","device":"d","dir":"/w","auth":"api","model":"chatm"},"messages":[{"role":"user","content":"check"}]}`, `external.model "chatm" uses chat, but claude-code needs anthropic`},
	} {
		err := runner.Check(context.Background(), by, json.RawMessage(tc.req))
		se, ok := err.(*server.Error)
		if !ok || se.Status != http.StatusBadRequest || se.Detail.Message != tc.want {
			t.Errorf("%s: got %v, want 400 %q", tc.name, err, tc.want)
		}
	}
	if err := runner.Check(context.Background(), by, json.RawMessage(`{"external":{"program":"claude-code","device":"d","dir":"/w","auth":"api","model":"anthm"},"messages":[{"role":"user","content":"check"}]}`)); err != nil {
		t.Errorf("valid external check failed: %v", err)
	}
}

func TestExternalOptionsShowProtocolAndPrograms(t *testing.T) {
	c := extClient(t, newFakeExternal())
	code, b := c.do("GET", "/v1/runs/options", "")
	if code != http.StatusOK {
		t.Fatalf("options: %d %s", code, b)
	}
	for _, want := range []string{
		`"name":"anthm","images":false,"effort":"","protocol":"anthropic"`,
		`"name":"chatm","images":false,"effort":"","protocol":"chat"`,
		`"name":"respm","images":false,"effort":"","protocol":"responses"`,
		`"programs":[{"name":"claude-code","title":"Claude Code","auth":["subscription","api"],"protocols":["anthropic"],"asks":true},{"name":"codex","title":"Codex","auth":["subscription","api"],"protocols":["responses"],"asks":true},{"name":"opencode","title":"OpenCode","auth":["subscription","api"],"protocols":["anthropic","chat","responses"],"asks":true},{"name":"antigravity","title":"Antigravity","auth":["subscription"],"protocols":[],"asks":false}]`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("options %s, want containing %s", b, want)
		}
	}

	// Without an offered External, programs is [] rather than null.
	noExt := newExternalInstance(t, testdb.New(t), &module.Offers{})
	code, b = noExt.do("GET", "/v1/runs/options", "")
	if code != http.StatusOK || !strings.Contains(string(b), `"programs":[]`) {
		t.Fatalf("options without external: %d %s, want containing \"programs\":[]", code, b)
	}
}
