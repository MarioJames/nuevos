package run

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
	"github.com/MarioJames/nuevos/server"
)

// History encoded for the run's protocol can be encoded again for the small
// model's when the summary goes to a model of another protocol, without the
// replay that belongs to the first protocol.
func TestMessagesForOtherProtocolDropsReplay(t *testing.T) {
	s := foldSession(t, anthropic.Messages{}, compactFoldEvents()...)
	out := s.messagesFor(len(s.history), llm.Chat{})
	for i, e := range out {
		if strings.Contains(string(e.Body), "thinking-secret") || strings.Contains(string(e.Body), "after-secret") {
			t.Errorf("entry %d keeps replay of another protocol: %s", i, e.Body)
		}
	}
	joined := ""
	for _, e := range out {
		joined += string(e.Body)
	}
	for _, want := range []string{"kept answer", "call_1", "found ann", "third question", "S"} {
		if !strings.Contains(joined, want) {
			t.Errorf("re-encoded history lacks %q: %s", want, joined)
		}
	}
}

// Complete to an anthropic model sends thinking off, none of the effort the
// model has configured, no tools, and caps the answer at 512 tokens.
func TestCompleteAnthropicSendsThinkingOffNoEffort(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, strings.Join([]string{
			`data: {"type":"message_start","message":{"usage":{"input_tokens":3}}}`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" title "}}`,
			`data: {"type":"content_block_stop","index":0}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`data: {"type":"message_stop"}`,
			"",
		}, "\n\n"))
	}))
	t.Cleanup(srv.Close)

	e := &Engine{
		Options: Options{
			Models: map[string]llm.Model{
				"tiny": {Protocol: anthropic.Messages{}, BaseURL: srv.URL, Name: "tiny-model", Effort: "high", Thinking: "adaptive", MaxOutputTokens: 9999},
				"big":  {Protocol: anthropic.Messages{}, BaseURL: srv.URL, Name: "big-model"},
			},
			Default: "big",
			Small:   "tiny",
		},
		llm: llm.NewClient(),
		hub: hub{subs: map[string]map[*Subscription]struct{}{}},
	}
	got, err := e.Complete(context.Background(), server.Identity{Tenant: "tenant-a", Subject: "ann"}, "Name it.", "hi")
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got != "title" {
		t.Errorf("answer = %q, want trimmed title", got)
	}
	if body["model"] != "tiny-model" {
		t.Errorf("model = %v, want tiny-model", body["model"])
	}
	if body["max_tokens"] != float64(512) {
		t.Errorf("max_tokens = %v, want 512", body["max_tokens"])
	}
	if thinking, ok := body["thinking"].(map[string]any); !ok || thinking["type"] != "disabled" {
		t.Errorf("thinking = %v, want disabled", body["thinking"])
	}
	if _, has := body["output_config"]; has {
		t.Errorf("output_config = %v, want none sent", body["output_config"])
	}
	if _, has := body["tools"]; has {
		t.Errorf("tools sent: %v", body["tools"])
	}
}
