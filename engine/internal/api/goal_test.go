package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

func TestHasExplicitDate(t *testing.T) {
	yes := []string{
		"You are helpful.\n\nThis conversation began on Monday, 2 January 2006.",
		"Current date: 2026-12-18",
		"Today is Friday, 18 December 2026.",
		"Today's date is 2026-12-18.",
		"当前日期：2026年12月18日",
		"今天是 2026年12月18日",
		"The date is 2026-12-18.",
		"Use today's date 2026-12-18 in answers",
		"2026-12-18 日期",
		"更新日期：2026-12-18",
	}
	for _, system := range yes {
		if !hasExplicitDate(system) {
			t.Errorf("hasExplicitDate(%q) = false, want true", system)
		}
	}
	no := []string{
		"You are helpful.",
		"This conversation is about today's plan.",
		"Release notes for 2026-12-18.",
		"Update 2026-12-18",
		"Candidate 2026-12-18",
		"Use the latest APIs.",
	}
	for _, system := range no {
		if hasExplicitDate(system) {
			t.Errorf("hasExplicitDate(%q) = true, want false", system)
		}
	}
}

func TestCreateRequestValidateGoalCheck(t *testing.T) {
	engine := &run.Engine{Options: run.Options{
		Models:   map[string]llm.Model{"m": {}},
		Toolsets: map[string]module.Toolset{},
	}}
	newRequest := func(goal, mode string) *createRequest {
		return &createRequest{
			Model:     "m",
			Messages:  []message{{Role: "user", Content: "hi"}},
			Goal:      goal,
			GoalCheck: mode,
		}
	}
	for _, mode := range []string{"", "auto", "always", "off"} {
		q := newRequest("deliver the report", mode)
		if err := q.validate(engine); err != nil {
			t.Errorf("goal_check %q: validate: %v", mode, err)
		}
		if q.Goal != "deliver the report" || q.GoalCheck != mode {
			t.Errorf("goal/goal_check = %q/%q, want preserved", q.Goal, q.GoalCheck)
		}
		if q.MaxTurns != defaultMaxTurns {
			t.Errorf("max_turns = %d, want default %d", q.MaxTurns, defaultMaxTurns)
		}
	}
	q := newRequest("goal", "sometimes")
	if err := q.validate(engine); err == nil || !strings.Contains(err.Error(), "goal_check") {
		t.Errorf("invalid goal_check: err = %v, want a mention of goal_check", err)
	}
}

type goalHTTPReply struct {
	status  int
	content string
	input   int64
	cached  int64
	output  int64
}

type goalHTTPModel struct {
	*httptest.Server
	mu       sync.Mutex
	replies  []goalHTTPReply
	requests []map[string]any
}

func newGoalHTTPModel(t *testing.T, replies ...goalHTTPReply) *goalHTTPModel {
	t.Helper()
	m := &goalHTTPModel{replies: replies}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.requests = append(m.requests, body)
		reply := goalHTTPReply{status: http.StatusTeapot}
		if len(m.replies) > 0 {
			reply, m.replies = m.replies[0], m.replies[1:]
		}
		m.mu.Unlock()
		if reply.status >= 400 {
			http.Error(w, "scripted failure", reply.status)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		frame := func(v any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		frame(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": reply.content}}}})
		frame(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "stop"}}})
		if reply.input != 0 || reply.cached != 0 || reply.output != 0 {
			frame(map[string]any{
				"choices": []any{},
				"usage": map[string]any{
					"prompt_tokens":         reply.input,
					"completion_tokens":     reply.output,
					"prompt_tokens_details": map[string]any{"cached_tokens": reply.cached},
				},
			})
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(m.Close)
	return m
}

func (m *goalHTTPModel) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.requests)
}

func (m *goalHTTPModel) request(i int) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requests[i]
}

func TestGoalAndGoalCheckHTTP(t *testing.T) {
	dbURL := testdb.New(t)
	m := newGoalHTTPModel(t,
		goalHTTPReply{content: "draft answer", input: 10, cached: 4, output: 5},
		goalHTTPReply{content: "```json\n{\"done\":false,\"missing\":\"compute the total\"}\n```", input: 10, cached: 4, output: 5},
		goalHTTPReply{content: "final answer", input: 10, cached: 4, output: 5},
		goalHTTPReply{content: `{"done":true}`, input: 10, cached: 4, output: 5},
	)
	st, err := store.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	const testKey = "goal-test-key"
	who := server.New("test", server.Backend(testKey))
	engine := run.NewEngine(st, run.Options{
		Models: map[string]llm.Model{
			"m":     {Protocol: llm.Chat{}, BaseURL: m.URL, APIKey: "k", Name: "m"},
			"small": {Protocol: llm.Chat{}, BaseURL: m.URL, APIKey: "k", Name: "small"},
		},
		Default: "m",
		Small:   "small",
		Rights:  who.Rights,
	})
	srv := httptest.NewServer(New(st, engine, who, &module.Offers{}))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		engine.Close(ctx)
		srv.Close()
		st.Close()
	})
	do := func(method, path, body string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("X-Tenant-ID", "tenant-a")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, b
	}

	code, body := do("POST", "/v1/runs", `{"model":"m","goal_check":"sometimes","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusBadRequest || !strings.Contains(string(body), "goal_check") {
		t.Fatalf("invalid goal_check: %d %s", code, body)
	}
	code, body = do("POST", "/v1/runs", `{"model":"m","goal":"compute the total","goal_check":"always","messages":[{"role":"user","content":"Add 2 and 3"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	var ref struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &ref); err != nil || ref.ID == "" {
		t.Fatalf("create response: %s (%v)", body, err)
	}
	var view struct {
		Status string      `json:"status"`
		Output string      `json:"output"`
		Usage  store.Usage `json:"usage"`
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		code, body = do("GET", "/v1/runs/"+ref.ID, "")
		if code != http.StatusOK {
			t.Fatalf("get: %d %s", code, body)
		}
		if err := json.Unmarshal(body, &view); err != nil {
			t.Fatalf("decode view: %v (%s)", err, body)
		}
		if view.Status == string(run.Completed) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not complete: %s", body)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if view.Output != "final answer" {
		t.Errorf("output = %q, want final answer", view.Output)
	}
	if view.Usage != (store.Usage{InputTokens: 40, CachedTokens: 16, OutputTokens: 20}) {
		t.Errorf("usage = %+v, want assistant plus evaluator usage", view.Usage)
	}
	if m.calls() != 4 {
		t.Fatalf("model calls = %d, want 4", m.calls())
	}
	for i, want := range []string{"m", "small", "m", "small"} {
		if got := m.request(i)["model"]; got != want {
			t.Errorf("request %d model = %v, want %s", i, got, want)
		}
	}
	code, body = do("GET", "/v1/runs/"+ref.ID+"/events", "")
	if code != http.StatusOK {
		t.Fatalf("events: %d %s", code, body)
	}
	events := string(body)
	for _, want := range []string{"event: goal_check", `"feedback":"compute the total"`, `"source":"evaluator"`} {
		if !strings.Contains(events, want) {
			t.Errorf("events lack %q: %s", want, events)
		}
	}
}
