package run

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
	"github.com/MarioJames/nuevos/engine/internal/llm/responses"
	"github.com/MarioJames/nuevos/engine/internal/store"
)

// newApprovalTestSession builds a session whose config has one free server
// tool (lookup) and one that needs approval on every call (pay).
func newApprovalTestSession() (*session, llm.ToolCall, llm.ToolCall) {
	free := llm.ToolCall{ID: "call_free", Name: "lookup", Arguments: `{"q":"ann"}`}
	gated := llm.ToolCall{ID: "call_pay", Name: "pay", Arguments: `{"to":"ann"}`}
	cfg := Config{
		Model:    "test-model",
		System:   "You are helpful.",
		MaxTurns: 10,
		ServerTools: []ServerTool{
			{Tool: llm.Tool{Name: "lookup", Description: "Look someone up.", Parameters: json.RawMessage(`{"type":"object"}`)}},
			{Tool: llm.Tool{Name: "pay", Description: "Pay someone.", Parameters: json.RawMessage(`{"type":"object"}`)}, Approve: true},
		},
	}
	s := newSession("run-test", "tenant-test", cfg, llm.Model{Protocol: llm.Chat{}, Name: "test-model"})
	return s, free, gated
}

func foldEvent(seq int64, typ string, data any) store.Event {
	b, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	return store.Event{Seq: seq, Type: typ, Data: b}
}

func applyFoldEvents(t *testing.T, s *session, events ...store.Event) {
	t.Helper()
	for _, e := range events {
		if err := s.apply(e); err != nil {
			t.Fatalf("apply seq %d type %q: %v", e.Seq, e.Type, err)
		}
	}
}

// entryContent decodes a chat-encoded entry back to its text, so assertions
// see real newlines and markers rather than their JSON escapes.
func entryContent(t *testing.T, e entry) string {
	t.Helper()
	var msg struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(e.enc.Body, &msg); err != nil {
		t.Fatalf("decode entry body %s: %v", e.enc.Body, err)
	}
	return msg.Content
}

// foldOneDeferred folds user, an assistant answer with a free and an approval
// call, the free call's result, and the deferral of the approval call.
func foldOneDeferred(t *testing.T, s *session, free, gated llm.ToolCall) {
	t.Helper()
	applyFoldEvents(t, s,
		foldEvent(1, userEvent, userData{Content: "Look up ann and pay her."}),
		foldEvent(2, assistantEvent, assistantData{
			Message:      llm.Message{Role: assistantEvent, ToolCalls: []llm.ToolCall{free, gated}},
			FinishReason: "tool_calls",
		}),
		foldEvent(3, toolEvent, assistantData{
			Message: llm.Message{Role: toolEvent, Content: "found ann", ToolCallID: free.ID},
		}),
		foldEvent(4, deferredEvent, deferredData{CallID: gated.ID, Name: gated.Name, Arguments: gated.Arguments}),
	)
}

func TestSessionFoldDeferred(t *testing.T) {
	s, free, gated := newApprovalTestSession()
	foldOneDeferred(t, s, free, gated)

	if len(s.pending) != 0 {
		t.Errorf("pending = %+v, want empty", s.pending)
	}
	if len(s.open) != 1 || s.open[0] != gated {
		t.Errorf("open = %+v, want [%+v]", s.open, gated)
	}
	if held := s.held(); len(held) != 0 {
		t.Errorf("held() = %+v, want empty", held)
	}
	last := s.history[len(s.history)-1]
	if last.role != toolEvent {
		t.Errorf("last history role = %q, want %q", last.role, toolEvent)
	}
	if body := entryContent(t, last); !strings.Contains(body, "Waiting for the user's approval") {
		t.Errorf("last history body = %s, want deferred text", body)
	}
}

func TestSessionDeferredApprovalNotice(t *testing.T) {
	s, free, gated := newApprovalTestSession()
	foldOneDeferred(t, s, free, gated)

	applyFoldEvents(t, s, foldEvent(5, approvalEvent, Approval{CallID: gated.ID, Approved: true}))
	if approved, ok := s.choices[gated.ID]; !ok || !approved {
		t.Errorf("choices[%q] = %v, %v; want true, true (choices %v)", gated.ID, approved, ok, s.choices)
	}
	if _, ok := s.allowed[gated.ID]; ok {
		t.Errorf("allowed contains %q (%v), want it absent", gated.ID, s.allowed)
	}

	applyFoldEvents(t, s, foldEvent(6, noticeEvent, noticeData{
		CallID: gated.ID, Name: gated.Name, Arguments: gated.Arguments,
		Outcome: approvedOutcome, Content: "paid ann",
	}))
	if len(s.open) != 0 {
		t.Errorf("open = %+v, want empty after notice", s.open)
	}
	if len(s.choices) != 0 {
		t.Errorf("choices = %v, want empty after notice", s.choices)
	}
	last := s.history[len(s.history)-1]
	if last.role != userEvent {
		t.Errorf("last history role = %q, want %q", last.role, userEvent)
	}
	body := entryContent(t, last)
	if !strings.Contains(body, "approved it and it ran") {
		t.Errorf("last history body = %s, want approved notice text", body)
	}
	if !strings.Contains(body, "<<<result\npaid ann\nresult>>>") {
		t.Errorf("last history body = %s, want content between the markers", body)
	}
}

func TestSessionCompactListsOpenDeferred(t *testing.T) {
	s, free, gated := newApprovalTestSession()
	foldOneDeferred(t, s, free, gated)

	applyFoldEvents(t, s, foldEvent(5, compactEvent, compactData{Summary: "S", Messages: 2}))

	if len(s.history) != 3 {
		t.Fatalf("history len = %d, want 3 (summary plus 2 kept entries)", len(s.history))
	}
	head := s.history[0]
	if head.role != userEvent {
		t.Errorf("first history role = %q, want %q", head.role, userEvent)
	}
	body := entryContent(t, head)
	if !strings.Contains(body, "\n\nS\n\n") {
		t.Errorf("first history body = %s, want summary %q", body, "S")
	}
	if !strings.Contains(body, "Calls that still wait for the user's approval") {
		t.Errorf("first history body = %s, want open deferred list", body)
	}
	if !strings.Contains(body, gated.ID) {
		t.Errorf("first history body = %s, want call id %q", body, gated.ID)
	}
}

func TestSessionTakenApprovals(t *testing.T) {
	s, _, _ := newApprovalTestSession()
	x := llm.ToolCall{ID: "call_x", Name: "pay", Arguments: `{"to":"ann"}`}
	y := llm.ToolCall{ID: "call_y", Name: "pay", Arguments: `{"to":"bob"}`}
	applyFoldEvents(t, s,
		foldEvent(1, userEvent, userData{Content: "Pay ann and bob."}),
		foldEvent(2, assistantEvent, assistantData{
			Message:      llm.Message{Role: assistantEvent, ToolCalls: []llm.ToolCall{x, y}},
			FinishReason: "tool_calls",
		}),
		foldEvent(3, deferredEvent, deferredData{CallID: x.ID, Name: x.Name, Arguments: x.Arguments}),
		foldEvent(4, deferredEvent, deferredData{CallID: y.ID, Name: y.Name, Arguments: y.Arguments}),
	)
	if !s.undecided(x.ID) || !s.undecided(y.ID) {
		t.Fatalf("precondition: undecided x=%v y=%v, open=%+v choices=%v",
			s.undecided(x.ID), s.undecided(y.ID), s.open, s.choices)
	}

	queued := func(id int64, data inboxData) store.Queued {
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatalf("marshal inbox row %d: %v", id, err)
		}
		return store.Queued{ID: id, Data: b}
	}
	rows := []store.Queued{
		queued(1, inboxData{Approvals: []Approval{{CallID: x.ID, Approved: true}}}),
		queued(2, inboxData{Approvals: []Approval{{CallID: y.ID, Approved: true}}}),
		queued(3, inboxData{Approvals: []Approval{{CallID: "call_unknown", Approved: true}}}),
		queued(4, inboxData{Approvals: []Approval{{CallID: x.ID, Approved: false}}}),
		queued(5, inboxData{userData: userData{Content: "thanks"}}),
	}
	// A notice draft in the same step already closes y.
	drafts := []draft{{noticeEvent, noticeData{
		CallID: y.ID, Name: y.Name, Arguments: y.Arguments,
		Outcome: approvedOutcome, Content: "paid bob",
	}}}

	got, err := s.taken(rows, drafts)
	if err != nil {
		t.Fatalf("taken: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("taken = %+v, want exactly an approval for x and the user message", got)
	}
	if got[0].typ != approvalEvent {
		t.Errorf("draft 0 type = %q, want %q", got[0].typ, approvalEvent)
	}
	approval, ok := got[0].data.(Approval)
	if !ok || approval != (Approval{CallID: x.ID, Approved: true}) {
		t.Errorf("draft 0 data = %#v, want Approval{%q true}", got[0].data, x.ID)
	}
	if got[1].typ != userEvent {
		t.Errorf("draft 1 type = %q, want %q", got[1].typ, userEvent)
	}
	message, ok := got[1].data.(userData)
	if !ok || message.Content != "thanks" {
		t.Errorf("draft 1 data = %#v, want userData content %q", got[1].data, "thanks")
	}
}

func TestSameArguments(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{"spacing differs only", `{"to":"ann"}`, `{ "to" : "ann" }`, true},
		{"different values", `{"to":"ann"}`, `{"to":"bob"}`, false},
		{"key order differs only", `{"a":1,"b":2}`, `{"b":2,"a":1}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sameArguments(tc.a, tc.b); got != tc.want {
				t.Errorf("sameArguments(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestRepeatedOpenCall(t *testing.T) {
	s, free, gated := newApprovalTestSession()
	foldOneDeferred(t, s, free, gated)

	same := llm.ToolCall{ID: "call_again", Name: gated.Name, Arguments: `{ "to" : "ann" }`}
	if text := s.repeated(same); !strings.Contains(text, gated.ID) {
		t.Errorf("repeated(same call) = %q, want text containing open call id %q", text, gated.ID)
	}
	differentValue := llm.ToolCall{ID: "call_other", Name: gated.Name, Arguments: `{"to":"bob"}`}
	if text := s.repeated(differentValue); text != "" {
		t.Errorf("repeated(different value) = %q, want empty", text)
	}
	differentName := llm.ToolCall{ID: "call_lookup", Name: free.Name, Arguments: gated.Arguments}
	if text := s.repeated(differentName); text != "" {
		t.Errorf("repeated(different name) = %q, want empty", text)
	}
}

// deferredEncodingHistory builds the encoded history a folded deferred call
// produces: an assistant answer with two calls, the first call's result, the
// deferred placeholder for the second, and the notice as a user message.
func deferredEncodingHistory(proto llm.Protocol, free, gated llm.ToolCall, notice string) []llm.Encoded {
	return []llm.Encoded{
		proto.Encode(llm.Message{Role: assistantEvent, ToolCalls: []llm.ToolCall{free, gated}}),
		proto.Encode(llm.Message{Role: toolEvent, Content: "found ann", ToolCallID: free.ID}),
		proto.Encode(llm.Message{Role: toolEvent, Content: deferredText, ToolCallID: gated.ID}),
		proto.Encode(llm.Message{Role: userEvent, Content: notice}),
	}
}

func TestDeferredCallEncoding(t *testing.T) {
	free := llm.ToolCall{ID: "call_a", Name: "lookup", Arguments: `{"q":"ann"}`}
	gated := llm.ToolCall{ID: "call_b", Name: "pay", Arguments: `{"to":"ann"}`}
	notice := noticeData{
		CallID: gated.ID, Name: gated.Name, Arguments: gated.Arguments,
		Outcome: approvedOutcome, Content: "paid ann",
	}.text()

	build := func(t *testing.T, proto llm.Protocol) []byte {
		t.Helper()
		req := proto.Build(
			llm.Model{Protocol: proto, Name: "test-model", APIKey: "k"},
			llm.Request{Messages: deferredEncodingHistory(proto, free, gated, notice)},
		)
		return bytes.Join(req.Body, nil)
	}

	t.Run("chat", func(t *testing.T) {
		var body struct {
			Messages []struct {
				Role       string          `json:"role"`
				Content    json.RawMessage `json:"content"`
				ToolCallID string          `json:"tool_call_id"`
				ToolCalls  []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(build(t, llm.Chat{}), &body); err != nil {
			t.Fatalf("decode chat body: %v", err)
		}
		if len(body.Messages) != 4 {
			t.Fatalf("messages = %+v, want assistant, two tool results, user", body.Messages)
		}
		content := func(raw json.RawMessage) string {
			var text string
			if err := json.Unmarshal(raw, &text); err != nil {
				t.Fatalf("decode content %s: %v", raw, err)
			}
			return text
		}
		assistant := body.Messages[0]
		if assistant.Role != assistantEvent || len(assistant.ToolCalls) != 2 ||
			assistant.ToolCalls[0].ID != free.ID || assistant.ToolCalls[1].ID != gated.ID {
			t.Fatalf("assistant message = %+v, want tool calls %q and %q", assistant, free.ID, gated.ID)
		}
		first := body.Messages[1]
		if first.Role != toolEvent || first.ToolCallID != free.ID || content(first.Content) != "found ann" {
			t.Errorf("first tool message = %+v content %q, want result for %q", first, content(first.Content), free.ID)
		}
		second := body.Messages[2]
		if second.Role != toolEvent || second.ToolCallID != gated.ID ||
			!strings.Contains(content(second.Content), "Waiting for the user's approval") {
			t.Errorf("second tool message = %+v content %q, want deferred placeholder for %q",
				second, content(second.Content), gated.ID)
		}
		user := body.Messages[3]
		userText := content(user.Content)
		if user.Role != userEvent || !strings.Contains(userText, "approved it and it ran") ||
			!strings.Contains(userText, "<<<result\npaid ann\nresult>>>") {
			t.Errorf("user message = %+v content %q, want the notice after both tool results", user, userText)
		}
	})

	t.Run("responses", func(t *testing.T) {
		var body struct {
			Input []struct {
				Type      string `json:"type"`
				Role      string `json:"role"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Output    string `json:"output"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"input"`
		}
		if err := json.Unmarshal(build(t, responses.Responses{}), &body); err != nil {
			t.Fatalf("decode responses body: %v", err)
		}
		if len(body.Input) != 5 {
			t.Fatalf("input = %+v, want two function calls, two outputs, user message", body.Input)
		}
		if body.Input[0].Type != "function_call" || body.Input[0].CallID != free.ID ||
			body.Input[1].Type != "function_call" || body.Input[1].CallID != gated.ID {
			t.Fatalf("function calls = %+v, want %q then %q", body.Input[:2], free.ID, gated.ID)
		}
		if body.Input[2].Type != "function_call_output" || body.Input[2].CallID != free.ID ||
			body.Input[2].Output != "found ann" {
			t.Errorf("first output = %+v, want result for %q", body.Input[2], free.ID)
		}
		if body.Input[3].Type != "function_call_output" || body.Input[3].CallID != gated.ID ||
			!strings.Contains(body.Input[3].Output, "Waiting for the user's approval") {
			t.Errorf("second output = %+v, want deferred placeholder for %q", body.Input[3], gated.ID)
		}
		last := body.Input[4]
		if last.Type != "message" || last.Role != userEvent || len(last.Content) != 1 ||
			!strings.Contains(last.Content[0].Text, "approved it and it ran") ||
			!strings.Contains(last.Content[0].Text, "<<<result\npaid ann\nresult>>>") {
			t.Errorf("last input = %+v, want the notice as a user message after both outputs", last)
		}
	})

	t.Run("anthropic", func(t *testing.T) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content []struct {
					Type      string `json:"type"`
					ID        string `json:"id"`
					Name      string `json:"name"`
					ToolUseID string `json:"tool_use_id"`
					Content   string `json:"content"`
					Text      string `json:"text"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(build(t, anthropic.Messages{}), &body); err != nil {
			t.Fatalf("decode anthropic body: %v", err)
		}
		if len(body.Messages) != 2 {
			t.Fatalf("messages = %+v, want one assistant and one user turn", body.Messages)
		}
		for i := 1; i < len(body.Messages); i++ {
			if body.Messages[i].Role == body.Messages[i-1].Role {
				t.Errorf("roles do not alternate at message %d: %+v", i, body.Messages)
			}
		}
		assistant := body.Messages[0]
		if assistant.Role != assistantEvent || len(assistant.Content) != 2 ||
			assistant.Content[0].Type != "tool_use" || assistant.Content[0].ID != free.ID ||
			assistant.Content[1].Type != "tool_use" || assistant.Content[1].ID != gated.ID {
			t.Fatalf("assistant message = %+v, want tool_use blocks %q and %q", assistant, free.ID, gated.ID)
		}
		user := body.Messages[1]
		if user.Role != userEvent || len(user.Content) != 3 {
			t.Fatalf("user message = %+v, want two tool_results then the notice text", user)
		}
		if user.Content[0].Type != "tool_result" || user.Content[0].ToolUseID != free.ID ||
			user.Content[0].Content != "found ann" {
			t.Errorf("first block = %+v, want tool_result for %q", user.Content[0], free.ID)
		}
		if user.Content[1].Type != "tool_result" || user.Content[1].ToolUseID != gated.ID ||
			!strings.Contains(user.Content[1].Content, "Waiting for the user's approval") {
			t.Errorf("second block = %+v, want deferred tool_result for %q", user.Content[1], gated.ID)
		}
		if user.Content[2].Type != "text" || !strings.Contains(user.Content[2].Text, "approved it and it ran") ||
			!strings.Contains(user.Content[2].Text, "<<<result\npaid ann\nresult>>>") {
			t.Errorf("third block = %+v, want the notice text after the tool_results", user.Content[2])
		}
	})
}
