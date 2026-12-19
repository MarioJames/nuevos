package llm_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/platform/llm"
)

func TestAddPutsMembersLast(t *testing.T) {
	brace := []byte{'}'}
	shared := [][]byte{[]byte(`{"model":"m"`), brace}
	r := llm.HTTPRequest{Body: shared}
	r.Add(llm.Field("a", 1), llm.Field("b", map[string]bool{"c": true}))
	if got, want := string(bytes.Join(r.Body, nil)), `{"model":"m","a":1,"b":{"c":true}}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
	if string(bytes.Join(shared, nil)) != `{"model":"m"}` {
		t.Errorf("Add changed the parts it was given: %s", bytes.Join(shared, nil))
	}
}

func TestBodyKeys(t *testing.T) {
	keys, err := llm.BodyKeys(llm.Model{Protocol: llm.Chat{}, Name: "m"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"model", "messages", "stream", "stream_options", "reasoning_effort", "max_completion_tokens", "tools", "tool_choice"} {
		if !slices.Contains(keys, want) {
			t.Errorf("keys %v lack %s", keys, want)
		}
	}
}

// A provider registers its protocol and its cards; settings find both by name.
func TestRegistry(t *testing.T) {
	llm.Register("test-provider", llm.Chat{Reasoning: true})
	llm.RegisterCards([]byte(`{"protocol":"test-provider","base_url":"https://p.example/v1","models":[
		{"id":"test-a","released":"2026-06-01","context_window":8,"max_output_tokens":4},
		{"id":"test-b","released":"2026-06-02","context_window":8,"max_output_tokens":4,"protocol":"openai-chat","base_url":"https://other.example"}]}`))
	if p, ok := llm.Named("test-provider"); !ok || p.Wire() != llm.WireChat {
		t.Errorf("Named: %v %v", p, ok)
	}
	a, _ := llm.CardOf("test-a")
	b, _ := llm.CardOf("test-b")
	if a.Protocol != "test-provider" || a.BaseURL != "https://p.example/v1" || b.Protocol != "openai-chat" || b.BaseURL != "https://other.example" {
		t.Errorf("cards: %+v %+v", a, b)
	}
	if _, ok := llm.CardOf("test-c"); ok {
		t.Error("a card nobody registered")
	}
	for name, f := range map[string]func(){
		"protocol twice": func() { llm.Register("test-provider", llm.Chat{}) },
		"card twice":     func() { llm.RegisterCards([]byte(`{"models":[{"id":"test-a"}]}`)) },
		"unknown field":  func() { llm.RegisterCards([]byte(`{"models":[{"id":"test-d","contxt":1}]}`)) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}

// With Reasoning, thinking text comes back as Replay and returns to the
// provider with its message; every assistant message carries the field.
func TestChatReasoning(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"let me "}}]}`,
		`data: {"choices":[{"delta":{"reasoning_content":"think"}}]}`,
		`data: {"choices":[{"delta":{"content":"hi"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"look","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`, ``,
	}, "\n\n")
	var shown strings.Builder
	p := llm.Chat{Reasoning: true}
	reply, err := p.Parse(llm.NewEvents(strings.NewReader(stream)), func(s string) { shown.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if shown.String() != "hi" || string(reply.Replay) != `"let me think"` || len(reply.ToolCalls) != 1 {
		t.Fatalf("shown %q, replay %s, calls %v", shown.String(), reply.Replay, reply.ToolCalls)
	}
	var back map[string]any
	enc := p.Encode(llm.Message{Role: "assistant", Content: reply.Content, ToolCalls: reply.ToolCalls, Replay: reply.Replay})
	if err := json.Unmarshal(enc.Body, &back); err != nil || back["reasoning_content"] != "let me think" {
		t.Errorf("sent back: %s", enc.Body)
	}
	if enc := p.Encode(llm.Message{Role: "assistant", Content: "plain"}); !strings.Contains(string(enc.Body), `"reasoning_content":""`) {
		t.Errorf("an assistant message without thinking: %s", enc.Body)
	}
	if enc := p.Encode(llm.Message{Role: "user", Content: "q"}); strings.Contains(string(enc.Body), "reasoning_content") {
		t.Errorf("a user message: %s", enc.Body)
	}
	plain, err := llm.Chat{}.Parse(llm.NewEvents(strings.NewReader(stream)), func(string) {})
	if err != nil || plain.Replay != nil {
		t.Errorf("the standard format keeps no thinking text: %s %v", plain.Replay, err)
	}
	if enc := (llm.Chat{}).Encode(llm.Message{Role: "assistant", Content: "x", Replay: reply.Replay}); strings.Contains(string(enc.Body), "reasoning_content") {
		t.Errorf("the standard format sends none: %s", enc.Body)
	}
}
