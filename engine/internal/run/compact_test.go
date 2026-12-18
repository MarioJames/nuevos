package run

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
	"github.com/MarioJames/nuevos/engine/internal/llm/responses"
	"github.com/MarioJames/nuevos/engine/internal/store"
)

// sizedEntries builds entries of the given token estimates. An entry's
// estimate is a third of its encoded body, so tokens*3 bytes make tokens.
func sizedEntries(sizes ...int) []entry {
	out := make([]entry, len(sizes))
	for i, n := range sizes {
		role := userEvent
		if i%2 == 1 {
			role = assistantEvent
		}
		out[i] = entry{role: role, enc: llm.Encoded{Body: bytes.Repeat([]byte{'x'}, n*3)}}
	}
	return out
}

func sizedHistory(n, each int) []entry {
	sizes := make([]int, n)
	for i := range sizes {
		sizes[i] = each
	}
	return sizedEntries(sizes...)
}

func TestCompactableUsesLimit(t *testing.T) {
	t.Run("recent messages follow the limit and the default is unchanged", func(t *testing.T) {
		s := &session{history: sizedHistory(20, 450)} // 9000 tokens in all
		// The default limit is 80% of the window: a quarter of it stays verbatim.
		if got := s.compactable(100000, 100000*8/10); got != 2 {
			t.Errorf("default compactable = %d, want 2", got)
		}
		// At a limit of 1000 only the last exchange stays.
		if got := s.compactable(100000, 1000); got != 19 {
			t.Errorf("compactable at 1000 = %d, want 19", got)
		}
	})

	t.Run("first user message uses an eighth of the limit", func(t *testing.T) {
		s := &session{history: sizedEntries(500, 100)}
		if got := s.compactable(100000, 800); got != 1 {
			t.Errorf("compactable = %d, want 1: the first message is over an eighth of 800", got)
		}
		if got := s.compactable(100000, 100000*8/10); got != 0 {
			t.Errorf("default compactable = %d, want 0", got)
		}
	})

	t.Run("the head fits the real window", func(t *testing.T) {
		s := &session{history: sizedHistory(200, 100)} // 20000 tokens in all
		// A limit of 1000 would allow a cut near the end, but the summarising
		// request holds at most 70% of the 10000-token window.
		if got := s.compactable(10000, 1000); got != 70 {
			t.Errorf("compactable = %d, want 70", got)
		}
	})
}

// compactCallEngine builds an engine whose model server only counts calls.
func compactCallEngine(t *testing.T, model llm.Model) (*Engine, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	model.BaseURL = srv.URL
	e := &Engine{
		Options: Options{Models: map[string]llm.Model{"m": model}},
		llm:     llm.NewClient(),
		hub:     hub{subs: map[string]map[*Subscription]struct{}{}},
	}
	return e, &calls
}

// At the limit or below it, compaction does not call the model: not at the
// default of 80% of the window, and not at a smaller compact_at.
func TestCompactDoesNotStartAtOrBelowLimit(t *testing.T) {
	tests := []struct {
		name   string
		model  llm.Model
		tokens int64
	}{
		{"default at 80%", llm.Model{Protocol: llm.Chat{}, Name: "m", ContextWindow: 1000}, 800},
		{"default below 80%", llm.Model{Protocol: llm.Chat{}, Name: "m", ContextWindow: 1000}, 799},
		{"compact_at at the limit", llm.Model{Protocol: llm.Chat{}, Name: "m", ContextWindow: 100000, CompactAt: 1000}, 1000},
		{"compact_at below the limit", llm.Model{Protocol: llm.Chat{}, Name: "m", ContextWindow: 100000, CompactAt: 1000}, 999},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, calls := compactCallEngine(t, tc.model)
			s := &session{id: "run-test", cfg: Config{Model: "m"}, proto: llm.Chat{}, tokens: tc.tokens}
			if err := e.compact(context.Background(), s); err != nil {
				t.Fatalf("compact: %v", err)
			}
			if got := calls.Load(); got != 0 {
				t.Errorf("model calls = %d, want 0", got)
			}
			if s.tokens != tc.tokens {
				t.Errorf("tokens = %d, want unchanged %d", s.tokens, tc.tokens)
			}
		})
	}
}

var thinkingReplay = json.RawMessage(`[{"type":"thinking","thinking":"thinking-secret","signature":"sig"},` +
	`{"type":"text","text":"kept answer"},` +
	`{"type":"tool_use","id":"call_1","name":"lookup","input":{"q":"ann"}}]`)

// compactFoldEvents is a history that a compaction of 3 messages leaves the
// kept assistant turn with its tool call, followed by the call's result and a
// new assistant turn written after the compaction.
func compactFoldEvents() []store.Event {
	kept := assistantData{
		Message: llm.Message{
			Content:   "kept answer",
			ToolCalls: []llm.ToolCall{{ID: "call_1", Name: "lookup", Arguments: `{"q":"ann"}`}},
			Replay:    thinkingReplay,
		},
		FinishReason: "tool_calls",
	}
	after := assistantData{
		Message: llm.Message{
			Content:   "after answer",
			ToolCalls: []llm.ToolCall{{ID: "call_2", Name: "lookup", Arguments: `{"q":"bob"}`}},
			Replay: json.RawMessage(`[{"type":"thinking","thinking":"after-secret","signature":"sig2"},` +
				`{"type":"text","text":"after answer"},` +
				`{"type":"tool_use","id":"call_2","name":"lookup","input":{"q":"bob"}}]`),
		},
		FinishReason: "tool_calls",
	}
	return []store.Event{
		foldEvent(1, userEvent, userData{Content: "first question"}),
		foldEvent(2, assistantEvent, assistantData{Message: llm.Message{Content: "old answer"}}),
		foldEvent(3, userEvent, userData{Content: "second question"}),
		foldEvent(4, assistantEvent, kept),
		foldEvent(5, toolEvent, assistantData{Message: llm.Message{Content: "found ann", ToolCallID: "call_1"}}),
		foldEvent(6, userEvent, userData{Content: "third question"}),
		foldEvent(7, compactEvent, compactData{Summary: "S", Messages: 3}),
		foldEvent(8, assistantEvent, after),
	}
}

func foldSession(t *testing.T, proto llm.Protocol, events ...store.Event) *session {
	t.Helper()
	cfg := Config{Model: "m", System: "You are helpful.", MaxTurns: 10}
	s := newSession("run-test", "tenant-test", cfg, llm.Model{Protocol: proto, Name: "m"})
	applyFoldEvents(t, s, events...)
	return s
}

func assistantBodies(s *session) []string {
	var out []string
	for _, h := range s.history {
		if h.role == assistantEvent {
			out = append(out, string(h.enc.Body))
		}
	}
	return out
}

func TestCompactDropsBoundThinkingFromKeptTurns(t *testing.T) {
	events := compactFoldEvents()
	s := foldSession(t, anthropic.Messages{}, events...)
	bodies := assistantBodies(s)
	if len(bodies) != 2 {
		t.Fatalf("assistant entries = %d, want the kept turn and the turn after (%v)", len(bodies), bodies)
	}
	kept, after := bodies[0], bodies[1]
	if strings.Contains(kept, "thinking") || strings.Contains(kept, "thinking-secret") {
		t.Errorf("kept entry still holds thinking: %s", kept)
	}
	for _, want := range []string{`"type":"text"`, "kept answer", `"type":"tool_use"`, "call_1", "lookup"} {
		if !strings.Contains(kept, want) {
			t.Errorf("kept entry %s does not contain %q", kept, want)
		}
	}
	if !strings.Contains(after, `"type":"thinking"`) || !strings.Contains(after, "after-secret") {
		t.Errorf("entry written after the compaction lost its thinking: %s", after)
	}
	// The tool result still matches the kept call.
	found := false
	for _, h := range s.history {
		if h.role == toolEvent && strings.Contains(string(h.enc.Body), "call_1") {
			found = true
		}
	}
	if !found {
		t.Errorf("no tool result for call_1 in history %+v", s.history)
	}
	// The estimate follows the re-encoded entries, not the dropped thinking.
	want := s.base
	for _, h := range s.history {
		want += h.tokens()
	}
	if s.tokens != want {
		t.Errorf("tokens = %d, want %d from the history entries", s.tokens, want)
	}

	// A session rebuilt from the same events encodes byte-identical messages.
	rebuilt := foldSession(t, anthropic.Messages{}, events...)
	if len(rebuilt.history) != len(s.history) {
		t.Fatalf("rebuilt history len = %d, want %d", len(rebuilt.history), len(s.history))
	}
	for i := range s.history {
		if rebuilt.history[i].role != s.history[i].role ||
			rebuilt.history[i].enc.Role != s.history[i].enc.Role ||
			!bytes.Equal(rebuilt.history[i].enc.Body, s.history[i].enc.Body) {
			t.Errorf("entry %d differs after rebuild: %s vs %s", i, rebuilt.history[i].enc.Body, s.history[i].enc.Body)
		}
	}
	if rebuilt.tokens != s.tokens {
		t.Errorf("rebuilt tokens = %d, want %d", rebuilt.tokens, s.tokens)
	}
}

func TestCompactKeepsEntriesOfOtherProtocols(t *testing.T) {
	for name, proto := range map[string]llm.Protocol{"chat": llm.Chat{}, "responses": responses.Responses{}} {
		t.Run(name, func(t *testing.T) {
			events := compactFoldEvents()
			// Apply everything before the compaction and note the kept entry.
			s := foldSession(t, proto, events[:6]...)
			var before string
			for _, h := range s.history {
				if h.role == assistantEvent && strings.Contains(string(h.enc.Body), "kept answer") {
					before = string(h.enc.Body)
				}
			}
			if before == "" {
				t.Fatalf("no kept assistant entry before the compaction: %+v", s.history)
			}
			applyFoldEvents(t, s, events[6:]...)
			bodies := assistantBodies(s)
			if len(bodies) != 2 || bodies[0] != before {
				t.Errorf("kept entry changed across the compaction:\nbefore %s\nafter  %v", before, bodies)
			}
		})
	}
}
