package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
)

// delegate stands for everything that takes longer than a request: a sub-agent,
// a video, a question to a colleague. It only remembers what was asked.
type delegate struct {
	mu   sync.Mutex
	jobs map[string]module.Scope
}

func (d *delegate) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{{Name: "delegate", Needs: "write"}, {Name: "whoami", Needs: "read"}}, nil
}

func (d *delegate) Call(_ context.Context, s module.Scope, name, _ string) (string, error) {
	if name == "whoami" {
		return s.Tenant + " " + string(s.Grant), nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.jobs[s.CallID] = s
	return "", module.ErrLater
}

func TestLateResults(t *testing.T) {
	m := newFakeModel(t, callReply([3]string{"c1", "team__delegate", `{}`}, [3]string{"c2", "team__whoami", `{}`}, [3]string{"c3", "team__delegate", `{}`}), textReply("done"))
	url := testdb.New(t)
	d := &delegate{jobs: map[string]module.Scope{}}
	opts := run.Options{Toolsets: map[string]module.Toolset{"team": d}}
	a := newInstance(t, url, m.URL, opts)
	if code, _ := a.do("POST", "/v1/runs", `{"model":"m","toolsets":{"nope":{}},"messages":[{"role":"user","content":"hi"}]}`); code != http.StatusBadRequest {
		t.Fatal("unknown toolset was accepted")
	}
	id := a.create(`{"model":"m","toolsets":{"team":{"role":"editor"}},"messages":[{"role":"user","content":"hi"}]}`)
	a.waitFor(id, run.Waiting)
	a.engine.Close(context.Background()) // the process restarts while the work goes on elsewhere

	b := newInstance(t, url, m.URL, opts)
	for _, call := range []string{"c1", "c3"} {
		s := d.jobs[call]
		if _, _, err := b.engine.Input(context.Background(), s.Tenant, s.RunID, run.Input{ToolResults: []run.ToolResult{{CallID: s.CallID, Content: "result of " + call}}}); err != nil {
			t.Fatal(err)
		}
	}
	b.waitFor(id, run.Completed)
	h := fmt.Sprint(m.request(1)["messages"])
	for _, want := range []string{"result of c1", "result of c3", `tenant-a {"role":"editor"}`} {
		if !strings.Contains(h, want) {
			t.Errorf("no %q in %s", want, h)
		}
	}
	if strings.Contains(h, "unknown") || m.calls() != 2 {
		t.Errorf("%d calls, history %s", m.calls(), h)
	}
}

// memo tells the model something before a run starts.
type memo struct{ bank }

func (*memo) Brief(_ context.Context, s module.Scope) (string, error) {
	return "Remember " + s.Subject + ".", nil
}

func TestBriefAndUsage(t *testing.T) {
	m := newFakeModel(t, textReply("one"), textReply("two"))
	c := newInstance(t, testdb.New(t), m.URL, run.Options{Toolsets: map[string]module.Toolset{"memo": &memo{}}})
	var told []module.RunStatus
	c.store.Publish = func(_ context.Context, _ pgx.Tx, _ string, s module.RunStatus) error {
		told = append(told, s)
		return nil
	}
	id := c.create(`{"model":"m","system":"Be brief.","toolsets":{"memo":{}},"messages":[{"role":"user","content":"hi"}]}`)
	c.waitFor(id, run.Completed)
	c.input(id, `{"message":"again"}`, http.StatusAccepted)
	c.waitFor(id, run.Completed)
	for i := range 2 {
		if h := fmt.Sprint(m.request(i)["messages"]); !strings.Contains(h, "Be brief.\n\nRemember .") {
			t.Fatalf("request %d: %s", i, h)
		}
	}
	first, last := told[1], told[3]
	if told[0].Model != "m" || told[0].OutputTokens != 0 || first.Status != "completed" || first.OutputTokens == 0 || last.OutputTokens != 2*first.OutputTokens || last.InputTokens != 2*first.InputTokens {
		t.Fatalf("told: %+v", told)
	}
}
