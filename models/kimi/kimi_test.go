package kimi_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/platform/llm"

	_ "github.com/MarioJames/nuevos/models/kimi"
)

func mustProtocol(t *testing.T) llm.Protocol {
	t.Helper()
	p, ok := llm.Named("kimi")
	if !ok {
		t.Fatal("protocol kimi is not registered")
	}
	if p.Wire() != llm.WireChat {
		t.Fatalf("wire = %q, want %q", p.Wire(), llm.WireChat)
	}
	return p
}

type builtRequest struct {
	Model           string            `json:"model"`
	Messages        []json.RawMessage `json:"messages"`
	ReasoningEffort *string           `json:"reasoning_effort"`
	Thinking        *struct {
		Type string  `json:"type"`
		Keep *string `json:"keep"`
	} `json:"thinking"`
	MaxCompletionTokens *int64            `json:"max_completion_tokens"`
	MaxTokens           *int64            `json:"max_tokens"`
	Tools               []json.RawMessage `json:"tools"`
	ToolChoice          json.RawMessage   `json:"tool_choice"`
}

func buildBody(t *testing.T, p llm.Protocol, m llm.Model, r llm.Request) (builtRequest, []byte) {
	t.Helper()
	req := p.Build(m, r)
	raw := bytes.Join(req.Body, nil)
	var body builtRequest
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("body is not valid JSON %q: %v", raw, err)
	}
	return body, raw
}

func baseModel(p llm.Protocol, name string) llm.Model {
	return llm.Model{Protocol: p, Name: name, BaseURL: "https://api.moonshot.cn/v1", APIKey: "test"}
}

func userRequest(p llm.Protocol, r llm.Request) llm.Request {
	r.Messages = []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "hello"})}
	return r
}

func effortOf(body builtRequest) string {
	if body.ReasoningEffort == nil {
		return ""
	}
	return *body.ReasoningEffort
}

func thinkingOf(body builtRequest) string {
	if body.Thinking == nil {
		return ""
	}
	return body.Thinking.Type
}

// k3 accepts only low, high and max as reasoning_effort and has no thinking
// parameter. Thinking off cannot be honoured, so it takes the cheapest level.
func TestK3EffortMapping(t *testing.T) {
	p := mustProtocol(t)
	cases := []struct {
		effort string
		want   string
	}{
		{"", ""},
		{"minimal", "low"},
		{"low", "low"},
		{"medium", "high"},
		{"high", "high"},
		{"xhigh", "max"},
		{"max", "max"},
	}
	for _, name := range []string{"kimi-k3.1-pro", "kimi-k3.1-pro-highspeed", "kimi-k3"} {
		for _, tc := range cases {
			m := baseModel(p, name)
			m.Effort = tc.effort
			body, _ := buildBody(t, p, m, userRequest(p, llm.Request{}))
			if got := effortOf(body); got != tc.want {
				t.Errorf("%s effort %q: reasoning_effort = %q, want %q", name, tc.effort, got, tc.want)
			}
			if got := thinkingOf(body); got != "" {
				t.Errorf("%s effort %q: thinking.type = %q, want none sent", name, tc.effort, got)
			}
		}
	}
}

func TestK3Thinking(t *testing.T) {
	p := mustProtocol(t)
	cases := []struct {
		thinking string
		want     string // reasoning_effort with no effort asked for
	}{
		{"", ""},
		{"adaptive", ""}, // model decides: provider default, nothing sent
		{"off", "low"},   // cannot turn off: cheapest accepted level
	}
	for _, tc := range cases {
		m := baseModel(p, "kimi-k3.1-pro")
		m.Thinking = tc.thinking
		body, _ := buildBody(t, p, m, userRequest(p, llm.Request{}))
		if got := effortOf(body); got != tc.want {
			t.Errorf("thinking %q: reasoning_effort = %q, want %q", tc.thinking, got, tc.want)
		}
		if got := thinkingOf(body); got != "" {
			t.Errorf("thinking %q: thinking.type = %q, want none sent", tc.thinking, got)
		}
	}
}

func TestK27CodeThinking(t *testing.T) {
	p := mustProtocol(t)
	cases := []struct {
		thinking string
		want     string
	}{
		{"", ""},
		{"adaptive", "enabled"},
		{"off", "enabled"}, // only enabled is accepted, disabled is an error there
	}
	for _, name := range []string{"kimi-k2.7-code", "kimi-k2.7-code-highspeed"} {
		for _, tc := range cases {
			for _, effort := range append([]string{""}, llm.Efforts...) {
				m := baseModel(p, name)
				m.Thinking, m.Effort = tc.thinking, effort
				body, _ := buildBody(t, p, m, userRequest(p, llm.Request{}))
				if got := thinkingOf(body); got != tc.want {
					t.Errorf("%s thinking %q effort %q: thinking.type = %q, want %q", name, tc.thinking, effort, got, tc.want)
				}
				if got := effortOf(body); got != "" {
					t.Errorf("%s thinking %q effort %q: reasoning_effort = %q, want none sent", name, tc.thinking, effort, got)
				}
			}
		}
	}
}

func TestK26Thinking(t *testing.T) {
	p := mustProtocol(t)
	cases := []struct {
		thinking string
		want     string
	}{
		{"", ""},
		{"adaptive", "enabled"},
		{"off", "disabled"},
	}
	for _, tc := range cases {
		for _, effort := range append([]string{""}, llm.Efforts...) {
			m := baseModel(p, "kimi-k2.6")
			m.Thinking, m.Effort = tc.thinking, effort
			body, _ := buildBody(t, p, m, userRequest(p, llm.Request{}))
			if got := thinkingOf(body); got != tc.want {
				t.Errorf("thinking %q effort %q: thinking.type = %q, want %q", tc.thinking, effort, got, tc.want)
			}
			if got := effortOf(body); got != "" {
				t.Errorf("thinking %q effort %q: reasoning_effort = %q, want none sent", tc.thinking, effort, got)
			}
			if body.Thinking != nil && body.Thinking.Keep != nil {
				t.Errorf("thinking %q: keep = %q, want none sent", tc.thinking, *body.Thinking.Keep)
			}
		}
	}
}

func TestToolsNoToolsAndOutputCap(t *testing.T) {
	p := mustProtocol(t)
	tools := p.EncodeTools([]llm.Tool{{Name: "get_weather", Description: "weather", Parameters: json.RawMessage(`{"type":"object"}`)}})
	for _, name := range []string{"kimi-k3.1-pro", "kimi-k2.7-code", "kimi-k2.6"} {
		m := baseModel(p, name)

		body, _ := buildBody(t, p, m, userRequest(p, llm.Request{Tools: tools, MaxOutputTokens: 512}))
		if len(body.Tools) != 1 {
			t.Errorf("%s: tools = %s, want one tool", name, body.Tools)
		}
		if len(body.ToolChoice) != 0 {
			t.Errorf("%s: tool_choice = %s, want none sent", name, body.ToolChoice)
		}
		if body.MaxCompletionTokens == nil || *body.MaxCompletionTokens != 512 {
			t.Errorf("%s: max_completion_tokens = %v, want 512", name, body.MaxTokens)
		}
		if body.MaxTokens != nil {
			t.Errorf("%s: max_tokens = %d, want none sent", name, *body.MaxTokens)
		}

		body, _ = buildBody(t, p, m, userRequest(p, llm.Request{Tools: tools, NoTools: true}))
		if len(body.Tools) != 1 {
			t.Errorf("%s NoTools: tools = %s, want tools kept", name, body.Tools)
		}
		if string(body.ToolChoice) != `"none"` {
			t.Errorf("%s NoTools: tool_choice = %s, want \"none\"", name, body.ToolChoice)
		}
		if body.MaxCompletionTokens != nil {
			t.Errorf("%s NoTools: max_completion_tokens = %d, want none sent", name, *body.MaxCompletionTokens)
		}
	}
}

func TestCheck(t *testing.T) {
	p := mustProtocol(t)
	for _, name := range []string{"kimi-k3.1-pro", "kimi-k3.1-pro-highspeed", "kimi-k3", "kimi-k2.7-code-highspeed", "kimi-k2.7-code", "kimi-k2.6"} {
		for _, thinking := range []string{"", "adaptive", "off"} {
			m := baseModel(p, name)
			m.Thinking = thinking
			if err := p.Check(m); err != nil {
				t.Errorf("%s thinking %q: Check = %v, want nil", name, thinking, err)
			}
		}
		m := baseModel(p, name)
		m.Thinking = "banana"
		if err := p.Check(m); err == nil {
			t.Errorf("%s thinking banana: Check = nil, want error", name)
		}
	}
}

// A stream in the shape Moonshot documents: reasoning_content first, then a
// little visible text and a tool call split over fragments, then usage.
const toolCallStream = `data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1792741110,"model":"kimi-k3.1-pro","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1792741110,"model":"kimi-k3.1-pro","choices":[{"index":0,"delta":{"reasoning_content":"I need the weather in Beijing."},"finish_reason":null}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1792741110,"model":"kimi-k3.1-pro","choices":[{"index":0,"delta":{"content":"Checking."},"finish_reason":null}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1792741110,"model":"kimi-k3.1-pro","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"get_weather_0_abc","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]},"finish_reason":null}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1792741110,"model":"kimi-k3.1-pro","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Beijing\"}"}}]},"finish_reason":"tool_calls"}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1792741110,"model":"kimi-k3.1-pro","choices":[],"usage":{"prompt_tokens":42,"completion_tokens":17,"total_tokens":59,"prompt_tokens_details":{"cached_tokens":10}}}

data: [DONE]
`

func TestParseThinkingAndToolCall(t *testing.T) {
	p := mustProtocol(t)
	var visible strings.Builder
	reply, err := p.Parse(llm.NewEvents(strings.NewReader(toolCallStream)), func(s string) { visible.WriteString(s) })
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if visible.String() != "Checking." {
		t.Errorf("onText = %q, want only visible text %q", visible.String(), "Checking.")
	}
	if reply.Content != "Checking." {
		t.Errorf("Content = %q, want %q", reply.Content, "Checking.")
	}
	if reply.FinishReason != "tool_calls" {
		t.Errorf("FinishReason = %q, want tool_calls", reply.FinishReason)
	}
	if len(reply.ToolCalls) != 1 {
		t.Fatalf("ToolCalls = %+v, want one call", reply.ToolCalls)
	}
	call := reply.ToolCalls[0]
	if call.ID != "get_weather_0_abc" || call.Name != "get_weather" || call.Arguments != `{"city":"Beijing"}` {
		t.Errorf("tool call = %+v, want get_weather with Beijing arguments", call)
	}
	if reply.Usage.Input != 42 || reply.Usage.Cached != 10 || reply.Usage.Output != 17 {
		t.Errorf("Usage = %+v, want input 42 cached 10 output 17", reply.Usage)
	}
	var reasoning string
	if err := json.Unmarshal(reply.Replay, &reasoning); err != nil {
		t.Fatalf("Replay %q is not a JSON string: %v", reply.Replay, err)
	}
	if reasoning != "I need the weather in Beijing." {
		t.Errorf("Replay reasoning = %q", reasoning)
	}

	// The thinking goes back with the assistant message, tool call included.
	encoded := p.Encode(llm.Message{Role: "assistant", Content: reply.Content, ToolCalls: reply.ToolCalls, Replay: reply.Replay})
	var sent struct {
		ReasoningContent *string `json:"reasoning_content"`
		ToolCalls        []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(encoded.Body, &sent); err != nil {
		t.Fatalf("Encode body %q: %v", encoded.Body, err)
	}
	if sent.ReasoningContent == nil || *sent.ReasoningContent != reasoning {
		t.Errorf("reasoning_content = %v, want the thinking back", sent.ReasoningContent)
	}
	if len(sent.ToolCalls) != 1 || sent.ToolCalls[0].Function.Name != "get_weather" {
		t.Errorf("tool_calls = %s, want the call sent back", encoded.Body)
	}

	// An assistant message without thinking text still carries the field,
	// empty, as Moonshot requires once thinking is on.
	encoded = p.Encode(llm.Message{Role: "assistant", Content: "hi"})
	if err := json.Unmarshal(encoded.Body, &sent); err != nil {
		t.Fatalf("Encode body %q: %v", encoded.Body, err)
	}
	if sent.ReasoningContent == nil || *sent.ReasoningContent != "" {
		t.Errorf("reasoning_content without thinking = %q, want empty string present", encoded.Body)
	}
}

func TestEncodeImage(t *testing.T) {
	p := mustProtocol(t)
	encoded := p.Encode(llm.Message{
		Role:    "user",
		Content: "describe",
		Images:  []llm.Image{{Type: "image/png", Data: []byte("png")}},
	})
	var sent struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
	}
	if err := json.Unmarshal(encoded.Body, &sent); err != nil {
		t.Fatalf("Encode body %q: %v", encoded.Body, err)
	}
	found := false
	for _, part := range sent.Content {
		if part.Type == "image_url" && part.ImageURL != nil && strings.HasPrefix(part.ImageURL.URL, "data:image/png;base64,") {
			found = true
		}
	}
	if !found {
		t.Errorf("content = %s, want an image_url data part", encoded.Body)
	}
}
