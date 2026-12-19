package models_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/platform/llm"
)

// TestLive runs a short agent loop against the real providers, to see that a
// model works before it is relied on. It runs only for the cards named in
// NUEVOS_LIVE_MODELS (ids separated by commas) and takes the key of each from
// NUEVOS_LIVE_KEY_<PROTOCOL>, the protocol of the card in upper case with _
// for -, such as NUEVOS_LIVE_KEY_DEEPSEEK:
//
//	NUEVOS_LIVE_MODELS=deepseek-flash NUEVOS_LIVE_KEY_DEEPSEEK=sk-… go test ./models -run TestLive -v
func TestLive(t *testing.T) {
	ids := strings.FieldsFunc(os.Getenv("NUEVOS_LIVE_MODELS"), func(r rune) bool { return r == ',' })
	if len(ids) == 0 {
		t.Skip("NUEVOS_LIVE_MODELS is not set")
	}
	client := llm.NewClient()
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			c, ok := llm.CardOf(id)
			if !ok {
				t.Fatalf("there is no card %q", id)
			}
			key := os.Getenv("NUEVOS_LIVE_KEY_" + strings.ToUpper(strings.ReplaceAll(c.Protocol, "-", "_")))
			if key == "" {
				t.Skipf("no key for protocol %q", c.Protocol)
			}
			p, _ := llm.Named(c.Protocol)
			m := llm.Model{Protocol: p, BaseURL: c.BaseURL, APIKey: key, Name: c.ID, ContextWindow: c.ContextWindow, MaxOutputTokens: c.MaxOutputTokens, Images: c.Images, Effort: c.Effort, Thinking: c.Thinking}
			// Thinking on where the model has it, so that what the provider wants
			// sent back between tool calls is really sent back.
			if adaptive := m; m.Thinking == "" {
				if adaptive.Thinking = "adaptive"; p.Check(adaptive) == nil {
					m = adaptive
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			ask := func(m llm.Model, r llm.Request) llm.Reply {
				t.Helper()
				var shown strings.Builder
				reply, err := client.Stream(ctx, m, r, func(s string) { shown.WriteString(s) })
				if err != nil {
					t.Fatalf("model call: %v", err)
				}
				if shown.String() != reply.Content {
					t.Errorf("shown %q, but the reply has %q", shown.String(), reply.Content)
				}
				return reply
			}
			tools := p.EncodeTools([]llm.Tool{{Name: "get_weather", Description: "The weather in a city right now.",
				Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}`)}})
			system := "You answer in one short sentence. For any question about weather you must call get_weather first."
			var history []llm.Encoded
			// Two turns that each need the tool: thinking from the first has to
			// survive the tool result and the next question.
			for city, weather := range map[string]string{"Paris": "18 degrees, sunny", "Oslo": "3 degrees, snow"} {
				history = append(history, p.Encode(llm.Message{Role: "user", Content: "What is the weather in " + city + "?"}))
				reply := ask(m, llm.Request{System: system, Messages: history, Tools: tools})
				if len(reply.ToolCalls) == 0 {
					t.Fatalf("%s: no tool call; the answer was %q (%s)", city, reply.Content, reply.FinishReason)
				}
				if !strings.Contains(reply.ToolCalls[0].Arguments, city) {
					t.Errorf("%s: arguments %s", city, reply.ToolCalls[0].Arguments)
				}
				thought := len(reply.Replay)
				history = append(history, p.Encode(llm.Message{Role: "assistant", Content: reply.Content, ToolCalls: reply.ToolCalls, Replay: reply.Replay}))
				for _, call := range reply.ToolCalls {
					history = append(history, p.Encode(llm.Message{Role: "tool", ToolCallID: call.ID, Content: weather}))
				}
				reply = ask(m, llm.Request{System: system, Messages: history, Tools: tools})
				if !strings.Contains(reply.Content, strings.Fields(weather)[0]) {
					t.Errorf("%s: the answer %q does not use the tool result", city, reply.Content)
				}
				if reply.Usage.Input == 0 || reply.Usage.Output == 0 {
					t.Errorf("%s: usage %+v", city, reply.Usage)
				}
				history = append(history, p.Encode(llm.Message{Role: "assistant", Content: reply.Content, ToolCalls: reply.ToolCalls, Replay: reply.Replay}))
				t.Logf("%s: %q, thinking sent back with the call: %d bytes, usage %+v", city, reply.Content, thought, reply.Usage)
			}
			// The summary of a conversation: the same history, tools defined but not to be called.
			if reply := ask(m, llm.Request{System: system, Messages: append(history[:len(history):len(history)], p.Encode(llm.Message{Role: "user", Content: "Summarise this conversation in one sentence."})), Tools: tools, NoTools: true}); reply.Content == "" || len(reply.ToolCalls) > 0 {
				t.Errorf("summary: %q, calls %v", reply.Content, reply.ToolCalls)
			}
			// A short helper call, as for the title of a conversation.
			helper := m
			helper.Effort, helper.Thinking = "", "off"
			if reply := ask(helper, llm.Request{System: "Answer with a title of at most five words.", Messages: []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "We talked about the weather in Paris and Oslo."})}, MaxOutputTokens: 512}); reply.Content == "" {
				t.Errorf("helper call: no text (%s)", reply.FinishReason)
			}
			// Every effort a run can ask for must be accepted.
			for _, effort := range llm.Efforts {
				e := m
				e.Effort = effort
				ask(e, llm.Request{Messages: []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "Say ok."})}})
			}
		})
	}
}
