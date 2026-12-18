package run

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/store"
)

func TestWantsDeliverable(t *testing.T) {
	yes := []string{
		"Create report.xlsx with the monthly totals",
		"请导出销售数据",
		"Make a slide deck for the board",
		"Generate report.docx and export it",
		"Save the result as results.csv",
		"导出为 PDF 文件",
		"交付文件给我",
		"Build a spreadsheet of expenses",
		"Create the PowerPoint presentation",
		"Write a word document summarizing the notes",
		"Use the workbook to calculate",
		"把结果保存为文件",
		"把结果生成文件",
		"画一个 logo.png",
		"Produce a chart.svg",
		"Bundle everything into archive.zip",
		"Render a one-page report.html",
	}
	for _, text := range yes {
		if !wantsDeliverable(text) {
			t.Errorf("wantsDeliverable(%q) = false, want true", text)
		}
	}
	no := []string{
		"Fix the nil pointer in engine.go",
		"Run go test ./... and explain failures",
		"What is the capital of France?",
		"List the files in the current directory",
		"Refactor the HTTP handler and add tests",
		"Summarize this error message",
		"Write a Python function that parses CSV data",
		"Explain how the repository is structured",
		"Check the logs for errors",
		"Update the README with the new flag",
	}
	for _, text := range no {
		if wantsDeliverable(text) {
			t.Errorf("wantsDeliverable(%q) = true, want false", text)
		}
	}
}

func newGoalSession(goal, mode string) *session {
	cfg := Config{
		Model:     "big",
		System:    "You are helpful.",
		MaxTurns:  10,
		Goal:      goal,
		GoalCheck: mode,
		ServerTools: []ServerTool{
			{Tool: llm.Tool{Name: "sandbox__export", Description: "Export files."}},
		},
	}
	return newSession("run-goal-test", "tenant-test", cfg, llm.Model{Protocol: llm.Chat{}, Name: "big"})
}

func TestGoalDeliverableGuard(t *testing.T) {
	e := &Engine{Options: Options{}}
	s := newGoalSession("", "")
	ctx := context.Background()
	applyFoldEvents(t, s,
		foldEvent(1, userEvent, userData{Content: "Create report.xlsx with the monthly totals."}),
		foldEvent(2, assistantEvent, assistantData{Message: llm.Message{Role: assistantEvent, ToolCalls: []llm.ToolCall{
			{ID: "c1", Name: "sandbox__write", Arguments: `{"path":"/work/report.xlsx"}`},
		}}}),
		foldEvent(3, toolEvent, assistantData{Message: llm.Message{Role: toolEvent, Content: `{"path":"/work/report.xlsx"}`, ToolCallID: "c1"}}),
	)
	fb, source, used := e.checkGoal(ctx, s, "I created the workbook.")
	if fb == "" || source != "deliverable" || used != (store.Usage{}) {
		t.Fatalf("checkGoal = %q, %q, %+v; want deliverable feedback", fb, source, used)
	}
	if !strings.Contains(fb, "sandbox__export") {
		t.Errorf("feedback = %q, want mention of sandbox__export", fb)
	}

	// A failed export does not satisfy the guard.
	applyFoldEvents(t, s,
		foldEvent(4, assistantEvent, assistantData{Message: llm.Message{Role: assistantEvent, ToolCalls: []llm.ToolCall{
			{ID: "c2", Name: "sandbox__export", Arguments: `{"paths":["report.xlsx"]}`},
		}}}),
		foldEvent(5, toolEvent, assistantData{Message: llm.Message{Role: toolEvent, Content: "Error: no such file", ToolCallID: "c2"}}),
	)
	if fb, _, _ := e.checkGoal(ctx, s, "Done."); fb == "" {
		t.Error("failed export must not clear the guard")
	}

	// A successful export clears it.
	applyFoldEvents(t, s,
		foldEvent(6, assistantEvent, assistantData{Message: llm.Message{Role: assistantEvent, ToolCalls: []llm.ToolCall{
			{ID: "c3", Name: "sandbox__export", Arguments: `{"paths":["report.xlsx"]}`},
		}}}),
		foldEvent(7, toolEvent, assistantData{Message: llm.Message{Role: toolEvent, Content: `{"files":[{"id":"f1"}]}`, ToolCallID: "c3"}}),
	)
	if fb, source, _ := e.checkGoal(ctx, s, "Done."); fb != "" || source != "" {
		t.Errorf("after successful export checkGoal = %q, %q, want empty", fb, source)
	}

	// A later successful edit invalidates the export.
	applyFoldEvents(t, s,
		foldEvent(8, assistantEvent, assistantData{Message: llm.Message{Role: assistantEvent, ToolCalls: []llm.ToolCall{
			{ID: "c4", Name: "sandbox__edit", Arguments: `{"path":"/work/report.xlsx"}`},
		}}}),
		foldEvent(9, toolEvent, assistantData{Message: llm.Message{Role: toolEvent, Content: "edited", ToolCallID: "c4"}}),
	)
	if fb, source, _ := e.checkGoal(ctx, s, "Done."); fb == "" || source != "deliverable" {
		t.Errorf("after edit checkGoal = %q, %q, want deliverable feedback", fb, source)
	}

	// A new user message resets the cycle state, so a stale mutation does not fire.
	applyFoldEvents(t, s, foldEvent(10, userEvent, userData{Content: "What is 2+2?"}))
	if s.sandboxMutated || s.sandboxExported || s.turnToolCalls != 0 || s.cycleTools != nil {
		t.Errorf("user event did not reset cycle state: mutated=%v exported=%v calls=%d tools=%v",
			s.sandboxMutated, s.sandboxExported, s.turnToolCalls, s.cycleTools)
	}
	if fb, source, _ := e.checkGoal(ctx, s, "4"); fb != "" || source != "" {
		t.Errorf("after new user message checkGoal = %q, %q, want empty", fb, source)
	}
}

type goalTestReply struct {
	status  int
	content string
	input   int64
	cached  int64
	output  int64
}

type goalTestModel struct {
	*httptest.Server
	mu       sync.Mutex
	replies  []goalTestReply
	requests []map[string]any
}

func newGoalTestModel(t *testing.T, replies ...goalTestReply) *goalTestModel {
	t.Helper()
	m := &goalTestModel{replies: replies}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.requests = append(m.requests, body)
		reply := goalTestReply{status: http.StatusTeapot}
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

func (m *goalTestModel) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.requests)
}

func (m *goalTestModel) request(i int) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requests[i]
}

func goalEvalEngine(t *testing.T, replies ...goalTestReply) (*Engine, *goalTestModel) {
	t.Helper()
	m := newGoalTestModel(t, replies...)
	e := &Engine{
		Options: Options{
			Models: map[string]llm.Model{
				"big":   {Protocol: llm.Chat{}, BaseURL: m.URL, APIKey: "k", Name: "big"},
				"small": {Protocol: llm.Chat{}, BaseURL: m.URL, APIKey: "k", Name: "small"},
			},
			Default: "big",
			Small:   "small",
		},
		llm: llm.NewClient(),
		hub: hub{subs: map[string]map[*Subscription]struct{}{}},
	}
	return e, m
}

func TestGoalEvaluatorExplicitGoal(t *testing.T) {
	e, m := goalEvalEngine(t, goalTestReply{
		content: `{"done":false,"missing":"include Q4 numbers"}`, input: 12, cached: 3, output: 5,
	})
	s := newGoalSession("Produce a Q4 summary with exact numbers", "")
	s.lastUserText = "Summarize the sales data"
	s.turns = 1
	s.turnToolCalls = 1
	s.cycleTools = []toolSummary{{Name: "sandbox__run", OK: true}, {Name: "sandbox__read", OK: false}}
	fb, source, used := e.checkGoal(context.Background(), s, "draft answer")
	if fb != "include Q4 numbers" || source != "evaluator" {
		t.Fatalf("checkGoal = %q, %q; want evaluator feedback", fb, source)
	}
	if used != (store.Usage{InputTokens: 12, CachedTokens: 3, OutputTokens: 5}) {
		t.Errorf("used = %+v, want evaluator usage", used)
	}
	if m.calls() != 1 {
		t.Fatalf("evaluator calls = %d, want 1", m.calls())
	}
	req := m.request(0)
	if req["model"] != "small" {
		t.Errorf("evaluator model = %v, want small", req["model"])
	}
	if _, ok := req["tools"]; ok {
		t.Errorf("evaluator request sent tools: %v", req["tools"])
	}
	body, _ := json.Marshal(req["messages"])
	for _, want := range []string{
		"Produce a Q4 summary with exact numbers", "Summarize the sales data",
		"draft answer", "sandbox__run: ok", "sandbox__read: failed",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("evaluator request lacks %q: %s", want, body)
		}
	}
}

func TestGoalEvaluatorAutoMode(t *testing.T) {
	ctx := context.Background()
	e, m := goalEvalEngine(t)
	for _, turns := range []int{0, 1} {
		s := newGoalSession("", "")
		s.lastUserText = "What is 2+2?"
		s.turns = turns
		s.turnToolCalls = 1
		fb, source, used := e.checkGoal(ctx, s, "4")
		if fb != "" || source != "" || used != (store.Usage{}) {
			t.Errorf("turns=%d checkGoal = %q, %q, %+v; want empty", turns, fb, source, used)
		}
	}
	s := newGoalSession("", "")
	s.lastUserText = "What is 2+2?"
	s.turns = 2
	s.turnToolCalls = 0
	if fb, source, used := e.checkGoal(ctx, s, "4"); fb != "" || source != "" || used != (store.Usage{}) {
		t.Errorf("third turn without tools checkGoal = %q, %q, %+v; want empty", fb, source, used)
	}
	if m.calls() != 0 {
		t.Fatalf("evaluator calls = %d, want 0", m.calls())
	}

	e2, m2 := goalEvalEngine(t, goalTestReply{content: `{"done":true}`, input: 9, output: 2})
	s3 := newGoalSession("", "")
	s3.lastUserText = "Build the report"
	s3.turns = 2 // this reply is the third turn
	s3.turnToolCalls = 1
	s3.cycleTools = []toolSummary{{Name: "sandbox__run", OK: true}}
	fb, source, used := e2.checkGoal(ctx, s3, "final")
	if fb != "" || source != "" {
		t.Errorf("done checkGoal = %q, %q; want empty", fb, source)
	}
	if used != (store.Usage{InputTokens: 9, OutputTokens: 2}) {
		t.Errorf("used = %+v, want evaluator usage even when done", used)
	}
	if m2.calls() != 1 {
		t.Errorf("evaluator calls = %d, want 1", m2.calls())
	}
}

func TestGoalCheckModes(t *testing.T) {
	ctx := context.Background()
	t.Run("off disables the guard", func(t *testing.T) {
		e, m := goalEvalEngine(t)
		s := newGoalSession("make a report", "off")
		fb, source, used := e.checkGoal(ctx, s, "answer")
		if fb != "" || source != "" || used != (store.Usage{}) || m.calls() != 0 {
			t.Errorf("off checkGoal = %q, %q, %+v, calls=%d; want empty and no call", fb, source, used, m.calls())
		}
	})
	t.Run("always evaluates the first turn", func(t *testing.T) {
		e, m := goalEvalEngine(t, goalTestReply{content: `{"done":false,"missing":"cite sources"}`})
		s := newGoalSession("", "always")
		fb, source, _ := e.checkGoal(ctx, s, "answer")
		if fb != "cite sources" || source != "evaluator" || m.calls() != 1 {
			t.Errorf("always checkGoal = %q, %q, calls=%d; want evaluator feedback", fb, source, m.calls())
		}
	})
	t.Run("engine default mode is used when the run leaves it empty", func(t *testing.T) {
		e, m := goalEvalEngine(t, goalTestReply{content: `{"done":false,"missing":"do it"}`})
		e.GoalCheck = "always"
		s := newGoalSession("", "")
		fb, source, _ := e.checkGoal(ctx, s, "answer")
		if fb != "do it" || source != "evaluator" || m.calls() != 1 {
			t.Errorf("engine mode checkGoal = %q, %q, calls=%d; want evaluator feedback", fb, source, m.calls())
		}
	})
}

func TestGoalEvaluatorFencedJSON(t *testing.T) {
	for _, content := range []string{
		"```json\n{\"done\":false,\"missing\":\"fix the header row\"}\n```",
		"```\n{\"done\":false,\"missing\":\"  fix the header row  \"}\n```",
	} {
		e, m := goalEvalEngine(t, goalTestReply{content: content, input: 5, output: 1})
		s := newGoalSession("", "")
		s.turns = 2
		s.turnToolCalls = 1
		s.lastUserText = "make it"
		fb, source, used := e.checkGoal(context.Background(), s, "answer")
		if fb != "fix the header row" || source != "evaluator" {
			t.Errorf("fenced checkGoal = %q, %q; want trimmed feedback", fb, source)
		}
		if used != (store.Usage{InputTokens: 5, OutputTokens: 1}) {
			t.Errorf("fenced used = %+v, want 5/0/1", used)
		}
		if m.calls() != 1 {
			t.Errorf("fenced calls = %d, want 1", m.calls())
		}
	}
}

func TestGoalEvaluatorMaxChecks(t *testing.T) {
	e, m := goalEvalEngine(t, goalTestReply{content: `{"done":false,"missing":"never"}`})
	s := newGoalSession("goal", "")
	applyFoldEvents(t, s,
		foldEvent(1, goalCheckEvent, goalCheckData{Feedback: "first"}),
		foldEvent(2, goalCheckEvent, goalCheckData{Feedback: "second"}),
	)
	if s.goalChecks != maxGoalChecks {
		t.Fatalf("goalChecks = %d, want %d", s.goalChecks, maxGoalChecks)
	}
	fb, source, used := e.checkGoal(context.Background(), s, "answer")
	if fb != "" || source != "" || used != (store.Usage{}) || m.calls() != 0 {
		t.Errorf("capped checkGoal = %q, %q, %+v, calls=%d; want empty and no call", fb, source, used, m.calls())
	}
}

func TestGoalEvaluatorFailsOpen(t *testing.T) {
	useFastRetries(t)
	ctx := context.Background()
	t.Run("http 500", func(t *testing.T) {
		e, m := goalEvalEngine(t, goalTestReply{status: http.StatusInternalServerError})
		s := newGoalSession("goal", "")
		fb, source, used := e.checkGoal(ctx, s, "answer")
		if fb != "" || source != "" || used != (store.Usage{}) {
			t.Errorf("500 checkGoal = %q, %q, %+v; want empty", fb, source, used)
		}
		if m.calls() == 0 {
			t.Error("evaluator was not called")
		}
	})
	t.Run("garbage JSON", func(t *testing.T) {
		e, m := goalEvalEngine(t, goalTestReply{content: "not json", input: 7, output: 2})
		s := newGoalSession("goal", "")
		fb, source, used := e.checkGoal(ctx, s, "answer")
		if fb != "" || source != "" {
			t.Errorf("garbage checkGoal = %q, %q; want empty", fb, source)
		}
		if used != (store.Usage{InputTokens: 7, OutputTokens: 2}) {
			t.Errorf("garbage used = %+v, want evaluator usage", used)
		}
		if m.calls() != 1 {
			t.Errorf("garbage calls = %d, want 1", m.calls())
		}
	})
	t.Run("missing evaluator model", func(t *testing.T) {
		e, m := goalEvalEngine(t)
		delete(e.Models, "small")
		s := newGoalSession("goal", "")
		e.Small = "small"
		fb, source, used := e.checkGoal(ctx, s, "answer")
		if fb != "" || source != "" || used != (store.Usage{}) || m.calls() != 0 {
			t.Errorf("missing model checkGoal = %q, %q, %+v, calls=%d; want empty", fb, source, used, m.calls())
		}
	})
}

func TestGoalCheckFold(t *testing.T) {
	s := newGoalSession("", "")
	events := []store.Event{
		foldEvent(1, userEvent, userData{Content: "Build report.xlsx"}),
		foldEvent(2, assistantEvent, assistantData{Message: llm.Message{Role: assistantEvent, ToolCalls: []llm.ToolCall{
			{ID: "c1", Name: "sandbox__write", Arguments: `{"path":"report.xlsx"}`},
			{ID: "c2", Name: "sandbox__export", Arguments: `{"paths":["report.xlsx"]}`},
		}}}),
		foldEvent(3, toolEvent, assistantData{Message: llm.Message{Role: toolEvent, Content: `{"path":"/work/report.xlsx"}`, ToolCallID: "c1"}}),
		foldEvent(4, toolEvent, assistantData{Message: llm.Message{Role: toolEvent, Content: `{"files":[{"id":"f1"}]}`, ToolCallID: "c2"}}),
		foldEvent(5, goalCheckEvent, goalCheckData{Feedback: "export the file", Source: "deliverable"}),
	}
	applyFoldEvents(t, s, events...)
	if s.turns != 1 {
		t.Errorf("turns = %d, want 1 (goal check must not reset turns)", s.turns)
	}
	if s.goalChecks != 1 {
		t.Errorf("goalChecks = %d, want 1", s.goalChecks)
	}
	if s.lastUserText != "Build report.xlsx" {
		t.Errorf("lastUserText = %q, want Build report.xlsx", s.lastUserText)
	}
	if s.turnToolCalls != 2 {
		t.Errorf("turnToolCalls = %d, want 2", s.turnToolCalls)
	}
	if len(s.cycleTools) != 2 || s.cycleTools[0] != (toolSummary{Name: "sandbox__write", OK: true}) ||
		s.cycleTools[1] != (toolSummary{Name: "sandbox__export", OK: true}) {
		t.Errorf("cycleTools = %+v, want write and export ok", s.cycleTools)
	}
	if !s.sandboxMutated || !s.sandboxExported {
		t.Errorf("sandbox state mutated=%v exported=%v, want both true", s.sandboxMutated, s.sandboxExported)
	}
	if s.callNames["c1"] != "sandbox__write" || s.callNames["c2"] != "sandbox__export" {
		t.Errorf("callNames = %v", s.callNames)
	}
	last := s.history[len(s.history)-1]
	if last.role != userEvent {
		t.Errorf("goal check entry role = %q, want %q", last.role, userEvent)
	}
	body := entryContent(t, last)
	if !strings.HasPrefix(body, goalCheckIntro) || !strings.Contains(body, "export the file") {
		t.Errorf("goal check entry = %q, want intro and feedback", body)
	}

	// A rebuild from the same stored events reconstructs the same guard state.
	rebuilt := foldSession(t, llm.Chat{}, events...)
	if rebuilt.turns != s.turns || rebuilt.goalChecks != s.goalChecks || rebuilt.turnToolCalls != s.turnToolCalls ||
		rebuilt.lastUserText != s.lastUserText || rebuilt.sandboxMutated != s.sandboxMutated ||
		rebuilt.sandboxExported != s.sandboxExported || len(rebuilt.cycleTools) != len(s.cycleTools) ||
		rebuilt.callNames["c1"] != "sandbox__write" {
		t.Errorf("rebuilt state differs: %+v vs %+v", rebuilt, s)
	}
	if len(rebuilt.history) != len(s.history) ||
		entryContent(t, rebuilt.history[len(rebuilt.history)-1]) != body {
		t.Errorf("rebuilt history differs: last=%q, want %q",
			entryContent(t, rebuilt.history[len(rebuilt.history)-1]), body)
	}

	// A real user message resets the per-cycle state.
	applyFoldEvents(t, s, foldEvent(6, userEvent, userData{Content: "new question"}))
	if s.turns != 0 || s.goalChecks != 0 || s.turnToolCalls != 0 || s.sandboxMutated || s.sandboxExported ||
		s.cycleTools != nil || s.lastUserText != "new question" {
		t.Errorf("new user event did not reset state: turns=%d checks=%d calls=%d mutated=%v exported=%v tools=%v last=%q",
			s.turns, s.goalChecks, s.turnToolCalls, s.sandboxMutated, s.sandboxExported, s.cycleTools, s.lastUserText)
	}
}
