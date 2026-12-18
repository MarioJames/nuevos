package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/api"
	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

var errBlockBoom = errors.New("kaboom")

type blockCall struct {
	name, arguments string
	scope           module.Scope
}

// blockToolset is a toolset whose calls a block action may repeat.
type blockToolset struct {
	mu    sync.Mutex
	calls []blockCall
}

func (*blockToolset) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{
		{Name: "echo", Needs: "read"},
		{Name: "pay", Needs: "write", Changes: true},
		{Name: "boom", Needs: "read"},
		{Name: "later", Needs: "read"},
	}, nil
}

func (b *blockToolset) Call(_ context.Context, s module.Scope, name, arguments string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, blockCall{name, arguments, s})
	switch name {
	case "boom":
		return "", errBlockBoom
	case "later":
		return "", module.ErrLater
	case "echo":
		return "echo:" + arguments, nil
	default:
		return "did " + name + ":" + arguments, nil
	}
}

func (b *blockToolset) last(name string) (blockCall, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.calls) - 1; i >= 0; i-- {
		if b.calls[i].name == name {
			return b.calls[i], true
		}
	}
	return blockCall{}, false
}

func (b *blockToolset) count(name string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, c := range b.calls {
		if c.name == name {
			n++
		}
	}
	return n
}

// newBlockActionServer mirrors TestRunnerStartsOnce: rights come from members,
// the run actions are found through the offers, and the model first calls
// team__echo as call c1 and then finishes.
func newBlockActionServer(t *testing.T, ts *blockToolset, access members) (module.RunActions, module.Runner, client) {
	t.Helper()
	ctx := context.Background()
	m := newFakeModel(t, callReply([3]string{"c1", "team__echo", `{}`}), textReply("done"))
	st, err := store.Open(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	srv := server.New("test", server.Backend(key))
	srv.Access = access
	engine := run.NewEngine(st, run.Options{
		Rights:   srv.Rights,
		Models:   map[string]llm.Model{"m": {Protocol: llm.Chat{}, BaseURL: m.URL, APIKey: "k", Name: "m"}},
		Toolsets: map[string]module.Toolset{"team": ts},
	})
	t.Cleanup(func() { engine.Close(context.Background()) })
	offers := &module.Offers{}
	handler := api.New(st, engine, srv, offers)
	actions, ok := module.Find[module.RunActions](offers)
	if !ok {
		t.Fatal("the engine offers no RunActions")
	}
	runner, ok := module.Find[module.Runner](offers)
	if !ok {
		t.Fatal("the engine offers no Runner")
	}
	web := httptest.NewServer(handler)
	t.Cleanup(web.Close)
	return actions, runner, client{t, web.URL, "tenant-a", engine, st}
}

func blockStatus(t *testing.T, err error, status int) *server.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("want status %d, got no error", status)
	}
	e, ok := errors.AsType[*server.Error](err)
	if !ok || e.Status != status {
		t.Fatalf("want status %d, got %v (%T)", status, err, err)
	}
	return e
}

func blockEvent(seq int64, typ, data string) store.Event {
	return store.Event{Seq: seq, Type: typ, Data: json.RawMessage(data)}
}

// storeBlockRun writes a finished run with the given events straight to the log,
// for the shapes a live run is hard to reach in: a call still pending, and a
// deferred call whose outcome arrived as a notice.
func storeBlockRun(t *testing.T, st *store.Store, id string, cfg run.Config, events []store.Event) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	row := store.Run{ID: id, Tenant: "tenant-a", Subject: cfg.By.Subject, Status: "completed", Config: raw, LastSeq: int64(len(events)), CreatedAt: time.Now()}
	if err := st.Create(context.Background(), row, "block-test", events, nil, "", module.RunStatus{}); err != nil {
		t.Fatal(err)
	}
}

func TestRunActions(t *testing.T) {
	ctx := context.Background()
	ts := &blockToolset{}
	access := members{
		"ann":     {"*:read": server.All, "*:write": server.All},
		"eve":     {"*:read": server.All, "*:write": server.All},
		"noread":  {"*:write": server.All},
		"nowrite": {"*:read": server.All},
	}
	actions, runner, c := newBlockActionServer(t, ts, access)
	ann := server.Identity{Tenant: "tenant-a", Subject: "ann"}
	eve := server.Identity{Tenant: "tenant-a", Subject: "eve"}
	noread := server.Identity{Tenant: "tenant-a", Subject: "noread"}
	nowrite := server.Identity{Tenant: "tenant-a", Subject: "nowrite"}

	const id = "run_block"
	body := []byte(`{"model":"m","toolsets":{"team":{"role":"editor"}},"messages":[{"role":"user","content":"hi"}]}`)
	if err := runner.Start(ctx, ann, id, body); err != nil {
		t.Fatal(err)
	}
	c.waitFor(id, run.Completed)

	cfg := run.Config{
		By:    ann,
		Model: "m",
		ServerTools: []run.ServerTool{
			{Tool: llm.Tool{Name: "team__echo"}, Set: "team", Needs: "team:read"},
			{Tool: llm.Tool{Name: "team__pay"}, Set: "team", Needs: "team:write", Changes: true},
			{Tool: llm.Tool{Name: "ghost__echo"}, Set: "ghost", Needs: "ghost:read"},
		},
		Grants: map[string]json.RawMessage{"team": json.RawMessage(`{"role":"editor"}`)},
	}
	storeBlockRun(t, c.store, "run_pending", cfg, []store.Event{
		blockEvent(1, "user", `{"content":"hi"}`),
		blockEvent(2, "assistant", `{"tool_calls":[{"id":"cp","name":"team__echo","arguments":"{}"}]}`),
		blockEvent(3, "status", `{"status":"waiting"}`),
	})
	storeBlockRun(t, c.store, "run_notice", cfg, []store.Event{
		blockEvent(1, "user", `{"content":"hi"}`),
		blockEvent(2, "assistant", `{"tool_calls":[{"id":"cn","name":"team__pay","arguments":"{}"}]}`),
		blockEvent(3, "notice", `{"call_id":"cn","name":"team__pay","arguments":"{}","outcome":"approved","content":"paid ann"}`),
		blockEvent(4, "status", `{"status":"completed"}`),
	})
	storeBlockRun(t, c.store, "run_declined", cfg, []store.Event{
		blockEvent(1, "user", `{"content":"hi"}`),
		blockEvent(2, "assistant", `{"tool_calls":[{"id":"cd","name":"team__pay","arguments":"{}"}]}`),
		blockEvent(3, "notice", `{"call_id":"cd","name":"team__pay","arguments":"{}","outcome":"declined"}`),
		blockEvent(4, "status", `{"status":"completed"}`),
	})
	storeBlockRun(t, c.store, "run_ghost", cfg, []store.Event{
		blockEvent(1, "user", `{"content":"hi"}`),
		blockEvent(2, "status", `{"status":"completed"}`),
	})

	t.Run("ToolResult returns the stored result", func(t *testing.T) {
		name, result, err := actions.ToolResult(ctx, ann, id, "c1")
		if err != nil {
			t.Fatal(err)
		}
		if name != "team__echo" || result != "echo:{}" {
			t.Fatalf("got (%q, %q)", name, result)
		}
	})

	t.Run("ToolResult returns an approved notice as the result", func(t *testing.T) {
		name, result, err := actions.ToolResult(ctx, ann, "run_notice", "cn")
		if err != nil {
			t.Fatal(err)
		}
		if name != "team__pay" || result != "paid ann" {
			t.Fatalf("got (%q, %q)", name, result)
		}
	})

	t.Run("ToolResult without a stored result is 404", func(t *testing.T) {
		for runID, callID := range map[string]string{id: "nope", "run_pending": "cp", "run_declined": "cd"} {
			_, _, err := actions.ToolResult(ctx, ann, runID, callID)
			if e := blockStatus(t, err, http.StatusNotFound); e.Detail.Message != "there is no such tool call" {
				t.Errorf("%s/%s: %q", runID, callID, e.Detail.Message)
			}
		}
	})

	t.Run("ToolResult of a run of someone else is 404", func(t *testing.T) {
		_, _, err := actions.ToolResult(ctx, eve, id, "c1")
		if e := blockStatus(t, err, http.StatusNotFound); e.Detail.Message != "there is no such run" {
			t.Fatalf("got %q", e.Detail.Message)
		}
		_, _, err = actions.ToolResult(ctx, ann, "run_nope", "c1")
		if e := blockStatus(t, err, http.StatusNotFound); e.Detail.Message != "there is no such run" {
			t.Fatalf("unknown run: got %q", e.Detail.Message)
		}
	})

	t.Run("ToolResult without runs:read is 403", func(t *testing.T) {
		_, _, err := actions.ToolResult(ctx, noread, id, "c1")
		if e := blockStatus(t, err, http.StatusForbidden); e.Detail.Message != "missing permission runs:read" {
			t.Fatalf("got %q", e.Detail.Message)
		}
	})

	t.Run("ToolResult rejects empty ids", func(t *testing.T) {
		for _, tc := range [][2]string{{"", "c1"}, {id, ""}} {
			if _, _, err := actions.ToolResult(ctx, ann, tc[0], tc[1]); err != nil {
				blockStatus(t, err, http.StatusBadRequest)
			} else {
				t.Errorf("run %q call %q: want an error", tc[0], tc[1])
			}
		}
	})

	t.Run("CallTool runs a granted tool with the run grant", func(t *testing.T) {
		out, err := actions.CallTool(ctx, ann, id, "team__echo", `{"x":1}`)
		if err != nil {
			t.Fatal(err)
		}
		if out != `echo:{"x":1}` {
			t.Fatalf("got %q", out)
		}
		call, ok := ts.last("echo")
		if !ok {
			t.Fatal("echo was not called")
		}
		s := call.scope
		if call.arguments != `{"x":1}` || s.Tenant != "tenant-a" || s.Subject != "ann" || s.RunID != id ||
			!strings.HasPrefix(s.CallID, "act_") || string(s.Grant) != `{"role":"editor"}` ||
			string(s.Grants["team"]) != `{"role":"editor"}` || s.Owner != "" {
			t.Fatalf("call: %+v scope %+v", call, s)
		}
	})

	t.Run("CallTool defaults empty arguments to an empty object", func(t *testing.T) {
		out, err := actions.CallTool(ctx, ann, id, "team__echo", "")
		if err != nil {
			t.Fatal(err)
		}
		if out != "echo:{}" {
			t.Fatalf("got %q", out)
		}
		if call, _ := ts.last("echo"); call.arguments != "{}" {
			t.Fatalf("arguments %q", call.arguments)
		}
	})

	t.Run("CallTool rejects empty ids", func(t *testing.T) {
		for _, tc := range [][2]string{{"", "team__echo"}, {id, ""}} {
			if _, err := actions.CallTool(ctx, ann, tc[0], tc[1], `{}`); err != nil {
				blockStatus(t, err, http.StatusBadRequest)
			} else {
				t.Errorf("run %q tool %q: want an error", tc[0], tc[1])
			}
		}
	})

	t.Run("CallTool of a tool the run was not granted is 403", func(t *testing.T) {
		for _, tool := range []string{"team__nope", "other__echo"} {
			_, err := actions.CallTool(ctx, ann, id, tool, `{}`)
			e := blockStatus(t, err, http.StatusForbidden)
			if e.Detail.Message != "tool \""+tool+"\" is not granted to this run" {
				t.Errorf("%s: got %q", tool, e.Detail.Message)
			}
		}
	})

	t.Run("CallTool of a run of someone else is 404", func(t *testing.T) {
		_, err := actions.CallTool(ctx, eve, id, "team__echo", `{}`)
		if e := blockStatus(t, err, http.StatusNotFound); e.Detail.Message != "there is no such run" {
			t.Fatalf("got %q", e.Detail.Message)
		}
	})

	t.Run("CallTool without runs:write is 403", func(t *testing.T) {
		_, err := actions.CallTool(ctx, nowrite, id, "team__echo", `{}`)
		if e := blockStatus(t, err, http.StatusForbidden); e.Detail.Message != "missing permission runs:write" {
			t.Fatalf("got %q", e.Detail.Message)
		}
	})

	t.Run("CallTool checks the live permission of the tool", func(t *testing.T) {
		before := ts.count("pay")
		access["ann"] = server.Grants{"*:read": server.All, "*:write": server.All, "team:write": server.Nothing}
		defer func() { access["ann"] = server.Grants{"*:read": server.All, "*:write": server.All} }()
		_, err := actions.CallTool(ctx, ann, id, "team__pay", `{}`)
		if e := blockStatus(t, err, http.StatusForbidden); e.Detail.Message != "missing permission team:write" {
			t.Fatalf("got %q", e.Detail.Message)
		}
		if ts.count("pay") != before {
			t.Fatal("pay ran although the permission was gone")
		}
	})

	t.Run("CallTool passes a tool error through", func(t *testing.T) {
		if _, err := actions.CallTool(ctx, ann, id, "team__boom", `{}`); !errors.Is(err, errBlockBoom) {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("CallTool refuses a tool that answers later", func(t *testing.T) {
		_, err := actions.CallTool(ctx, ann, id, "team__later", `{}`)
		if e := blockStatus(t, err, http.StatusBadRequest); e.Detail.Message != "async tools cannot run inside a block action" {
			t.Fatalf("got %q", e.Detail.Message)
		}
	})

	t.Run("CallTool of a toolset that is gone is 503", func(t *testing.T) {
		_, err := actions.CallTool(ctx, ann, "run_ghost", "ghost__echo", `{}`)
		if e := blockStatus(t, err, http.StatusServiceUnavailable); e.Detail.Message != `toolset "ghost" is not available` {
			t.Fatalf("got %q", e.Detail.Message)
		}
	})
}
