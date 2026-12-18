package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

func complete(t *testing.T, offers *module.Offers) module.Models {
	t.Helper()
	models, ok := module.Find[module.Models](offers)
	if !ok {
		t.Fatal("no module.Models offered")
	}
	return models
}

// Complete goes to the small model, without tools and without the effort the
// model has configured, and returns the trimmed answer.
func TestCompleteUsesSmallModel(t *testing.T) {
	m := newFakeModel(t, textReply("  A title  "))
	offers := &module.Offers{}
	newInstanceWith(t, testdb.New(t), m.URL, run.Options{Small: "small"}, offers)
	got, err := complete(t, offers).Complete(context.Background(), server.Identity{Tenant: "tenant-a", Subject: "ann"}, "Name the conversation.", "What is the weather?")
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got != "A title" {
		t.Errorf("answer = %q, want trimmed %q", got, "A title")
	}
	req := m.request(0)
	if req["model"] != "small" {
		t.Errorf("model = %v, want the small model's name small", req["model"])
	}
	if _, has := req["tools"]; has {
		t.Errorf("tools sent: %v", req["tools"])
	}
	if v, has := req["reasoning_effort"]; has {
		t.Errorf("reasoning_effort = %v, want none sent", v)
	}
	if req["max_completion_tokens"] != float64(512) {
		t.Errorf("max_completion_tokens = %v, want 512", req["max_completion_tokens"])
	}
}

// Without a small model, Complete goes to the default model.
func TestCompleteFallsBackToDefaultModel(t *testing.T) {
	m := newFakeModel(t, textReply("plain"))
	offers := &module.Offers{}
	newInstanceWith(t, testdb.New(t), m.URL, run.Options{}, offers)
	got, err := complete(t, offers).Complete(context.Background(), server.Identity{Tenant: "tenant-a", Subject: "ann"}, "", "hi")
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got != "plain" {
		t.Errorf("answer = %q, want plain", got)
	}
	if req := m.request(0); req["model"] != "real-model" {
		t.Errorf("model = %v, want the default model's real-model", req["model"])
	}
}

type toldUsage struct {
	Name, Tenant string
	Usage        module.ModelUsage
}

func usageRecorder(t *testing.T, out *[]toldUsage) module.Publish {
	return func(_ context.Context, _ pgx.Tx, name, tenant string, data any) error {
		u, ok := data.(module.ModelUsage)
		if !ok {
			t.Errorf("published %T, want module.ModelUsage", data)
			return nil
		}
		*out = append(*out, toldUsage{Name: name, Tenant: tenant, Usage: u})
		return nil
	}
}

// Complete records a runs.usage fact for the tenant and person of the call,
// under the configured model that answered.
func TestCompletePublishesModelUsage(t *testing.T) {
	m := newFakeModel(t, textReply("A title"))
	var told []toldUsage
	offers := &module.Offers{}
	newInstanceWith(t, testdb.New(t), m.URL, run.Options{Small: "small", Publish: usageRecorder(t, &told)}, offers)
	got, err := complete(t, offers).Complete(context.Background(), server.Identity{Tenant: "tenant-a", Subject: "ann"}, "Name it.", "hi")
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got != "A title" {
		t.Errorf("answer = %q, want A title", got)
	}
	want := toldUsage{Name: "runs.usage", Tenant: "tenant-a", Usage: module.ModelUsage{
		Subject: "ann", Model: "small", InputTokens: 10, CachedTokens: 4, OutputTokens: 5,
	}}
	if len(told) != 1 || told[0] != want {
		t.Fatalf("published facts: %+v, want %+v", told, want)
	}
}

// Without a small model, the usage fact names the default model.
func TestCompletePublishesUsageUnderDefaultModel(t *testing.T) {
	m := newFakeModel(t, textReply("plain"))
	var told []toldUsage
	offers := &module.Offers{}
	newInstanceWith(t, testdb.New(t), m.URL, run.Options{Publish: usageRecorder(t, &told)}, offers)
	if _, err := complete(t, offers).Complete(context.Background(), server.Identity{Tenant: "tenant-a", Subject: "bob"}, "", "hi"); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if len(told) != 1 || told[0].Tenant != "tenant-a" || told[0].Usage.Subject != "bob" || told[0].Usage.Model != "m" {
		t.Fatalf("published facts: %+v, want tenant-a bob under m", told)
	}
}

// A run's effort replaces the model's configured effort for that run only. A
// run begun with from uses the effort of its own request.
func TestRunEffortReplacesConfiguredEffort(t *testing.T) {
	m := newFakeModel(t, textReply("one"), textReply("two"), textReply("three"), textReply("four"))
	c := newServer(t, m.URL)

	id := c.create(`{"model":"m","effort":"xhigh","messages":[{"role":"user","content":"hi"}]}`)
	c.waitFor(id, run.Completed)
	if got := m.request(0)["reasoning_effort"]; got != "xhigh" {
		t.Errorf("reasoning_effort = %v, want xhigh", got)
	}

	// Without effort in the request the model's configured effort is sent.
	id2 := c.create(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	c.waitFor(id2, run.Completed)
	if got := m.request(1)["reasoning_effort"]; got != "medium" {
		t.Errorf("reasoning_effort without a request effort = %v, want the configured medium", got)
	}

	// A run with from uses its own effort, not the effort of the copied run.
	code, b := c.do("POST", "/v1/runs", `{"model":"m","effort":"low","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, b)
	}
	var ref struct {
		ID      string `json:"id"`
		LastSeq int64  `json:"last_seq"`
	}
	if err := json.Unmarshal(b, &ref); err != nil {
		t.Fatal(err)
	}
	c.waitFor(ref.ID, run.Completed)
	if got := m.request(2)["reasoning_effort"]; got != "low" {
		t.Errorf("reasoning_effort of the copied run = %v, want low", got)
	}
	id3 := c.create(fmt.Sprintf(`{"model":"m","effort":"high","from":{"run":%q,"after":%d}}`, ref.ID, ref.LastSeq))
	c.waitFor(id3, run.Completed)
	if got := m.request(3)["reasoning_effort"]; got != "high" {
		t.Errorf("reasoning_effort of a run with from = %v, want its own high", got)
	}
}

func TestInvalidEffortIsBadRequest(t *testing.T) {
	m := newFakeModel(t, textReply("done"))
	c := newServer(t, m.URL)
	code, b := c.do("POST", "/v1/runs", `{"model":"m","effort":"extreme","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusBadRequest || !strings.Contains(string(b), "invalid_request") {
		t.Errorf("invalid effort: %d %s, want 400 invalid_request", code, b)
	}
	if m.calls() != 0 {
		t.Errorf("model was asked %d times for a refused run", m.calls())
	}
}

// The effort is kept with the run, so the instance that takes it over after
// the first one stops sends the same effort again.
func TestRunEffortSurvivesTakeover(t *testing.T) {
	m := newFakeModel(t, hang, textReply("done"))
	a, b := newPair(t, m.URL, run.Options{})
	id := a.create(`{"model":"m","effort":"xhigh","messages":[{"role":"user","content":"hi"}]}`)
	until(t, "first model call", func() bool { return m.calls() == 1 })
	a.stop()
	if v := b.waitFor(id, run.Completed); v.Output != "done" {
		t.Fatalf("output %q after takeover", v.Output)
	}
	if got := m.request(0)["reasoning_effort"]; got != "xhigh" {
		t.Errorf("first call reasoning_effort = %v, want xhigh", got)
	}
	if got := m.request(1)["reasoning_effort"]; got != "xhigh" {
		t.Errorf("call after takeover reasoning_effort = %v, want xhigh", got)
	}
}

// With a small model set, it writes the compaction summary and the run's own
// model answers afterwards.
func TestCompactionUsesSmallModel(t *testing.T) {
	m := newFakeModel(t, textReply("THE SUMMARY"), textReply("done"))
	offers := &module.Offers{}
	c := newInstanceWith(t, testdb.New(t), m.URL, run.Options{Small: "small"}, offers)
	var msgs []string
	for i := range 10 { // about 1,100 estimated tokens, over early's compact_at of 500
		msgs = append(msgs, fmt.Sprintf(`{"role":%q,"content":"msg%d %s"}`, []string{"assistant", "user"}[i%2], i, strings.Repeat("x", 300)))
	}
	id := c.create(`{"model":"early","messages":[` + strings.Join(msgs, ",") + `]}`)
	c.waitFor(id, run.Completed)
	ask, rest := m.request(0), m.request(1)
	if ask["model"] != "small" {
		t.Errorf("summary request model = %v, want small", ask["model"])
	}
	if rest["model"] != "early" {
		t.Errorf("request after compaction model = %v, want early", rest["model"])
	}
	if s := fmt.Sprint(ask["messages"]); !strings.Contains(s, "msg0") || strings.Contains(s, "msg9") {
		t.Errorf("summary request: %s", s)
	}
	if s := fmt.Sprint(rest["messages"]); strings.Contains(s, "msg0") || !strings.Contains(s, "THE SUMMARY") || !strings.Contains(s, "msg9") {
		t.Errorf("request after compaction: %s", s)
	}
}
