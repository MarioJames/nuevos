package glm_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	_ "github.com/MarioJames/nuevos/models/glm"
	"github.com/MarioJames/nuevos/platform/llm"
)

func protocol(t *testing.T) llm.Protocol {
	t.Helper()
	p, ok := llm.Named("glm")
	if !ok {
		t.Fatal(`protocol "glm" is not registered`)
	}
	if got := p.Wire(); got != llm.WireChat {
		t.Errorf("Wire() = %q, want %q", got, llm.WireChat)
	}
	if p.ReplayBoundToHistory() {
		t.Error("ReplayBoundToHistory() = true, want false")
	}
	return p
}

func model(p llm.Protocol, name string) llm.Model {
	return llm.Model{
		Protocol: p, Name: name,
		BaseURL: "https://open.bigmodel.cn/api/paas/v4", APIKey: "test-key",
	}
}

func userRequest(p llm.Protocol, r llm.Request) llm.Request {
	r.Messages = []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "hi"})}
	return r
}

type thinkingBody struct {
	Type          string `json:"type"`
	ClearThinking *bool  `json:"clear_thinking"`
}

type builtBody struct {
	Model               string            `json:"model"`
	Stream              bool              `json:"stream"`
	Messages            []json.RawMessage `json:"messages"`
	ReasoningEffort     *string           `json:"reasoning_effort"`
	Thinking            *thinkingBody     `json:"thinking"`
	Tools               []json.RawMessage `json:"tools"`
	ToolChoice          json.RawMessage   `json:"tool_choice"`
	ToolStream          *bool             `json:"tool_stream"`
	MaxTokens           *int64            `json:"max_tokens"`
	MaxCompletionTokens *int64            `json:"max_completion_tokens"`
}

func build(t *testing.T, p llm.Protocol, m llm.Model, r llm.Request) (builtBody, []byte, llm.HTTPRequest) {
	t.Helper()
	req := p.Build(m, r)
	raw := bytes.Join(req.Body, nil)
	if !json.Valid(raw) {
		t.Fatalf("body is not valid JSON: %s", raw)
	}
	var body builtBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode body: %v (%s)", err, raw)
	}
	if body.MaxCompletionTokens != nil {
		t.Errorf("max_completion_tokens sent, want max_tokens: %s", raw)
	}
	return body, raw, req
}

func expectedEffort(kind, effort string) string {
	if effort == "" {
		return ""
	}
	switch kind {
	case "low-high-max":
		switch effort {
		case "minimal", "low":
			return "low"
		case "medium", "high":
			return "high"
		case "xhigh", "max":
			return "max"
		}
	case "high-max":
		switch effort {
		case "minimal", "low", "medium", "high":
			return "high"
		case "xhigh", "max":
			return "max"
		}
	}
	return ""
}

func effortOf(b builtBody) string {
	if b.ReasoningEffort == nil {
		return ""
	}
	return *b.ReasoningEffort
}

// GLM-5.3 and later always think and take low/high/max effort; GLM-5.2 can
// turn thinking off and takes high/max; earlier models and -turbo variants
// take no effort. Every engine setting must produce a valid, accepted request.
func TestBuildEffortAndThinking(t *testing.T) {
	p := protocol(t)
	specs := []struct {
		name     string
		kind     string
		alwaysOn bool
	}{
		{"glm-5.4", "low-high-max", true},
		{"glm-5.3-flash", "low-high-max", true},
		{"glm-5.2", "high-max", false},
		{"glm-5-turbo", "none", false},
		{"glm-4.7-flash", "none", false},
	}
	for _, spec := range specs {
		for _, thinking := range []string{"", "adaptive", "off"} {
			for _, effort := range append([]string{""}, llm.Efforts...) {
				m := model(p, spec.name)
				m.Thinking, m.Effort = thinking, effort
				body, raw, req := build(t, p, m, userRequest(p, llm.Request{}))
				if body.Model != spec.name {
					t.Errorf("%s: model = %q", spec.name, body.Model)
				}
				if !body.Stream {
					t.Errorf("%s: stream = false", spec.name)
				}
				if req.Path != "/chat/completions" || req.Header["Authorization"] != "Bearer test-key" {
					t.Errorf("%s: path = %q, auth = %q", spec.name, req.Path, req.Header["Authorization"])
				}

				wantEffort := expectedEffort(spec.kind, effort)
				wantThinking := ""
				wantClear := false
				switch thinking {
				case "adaptive":
					wantThinking, wantClear = "enabled", true
				case "off":
					if spec.alwaysOn {
						wantThinking, wantEffort = "enabled", "low"
					} else {
						wantThinking, wantEffort = "disabled", ""
					}
				}
				if got := effortOf(body); got != wantEffort {
					t.Errorf("%s thinking %q effort %q: reasoning_effort = %q, want %q (%s)", spec.name, thinking, effort, got, wantEffort, raw)
				}
				if wantThinking == "" {
					if body.Thinking != nil {
						t.Errorf("%s thinking %q effort %q: thinking = %+v, want absent (%s)", spec.name, thinking, effort, body.Thinking, raw)
					}
				} else {
					if body.Thinking == nil || body.Thinking.Type != wantThinking {
						t.Fatalf("%s thinking %q effort %q: thinking = %+v, want type %q (%s)", spec.name, thinking, effort, body.Thinking, wantThinking, raw)
					}
					if wantClear {
						if body.Thinking.ClearThinking == nil || *body.Thinking.ClearThinking {
							t.Errorf("%s thinking %q effort %q: clear_thinking = %v, want false (%s)", spec.name, thinking, effort, body.Thinking.ClearThinking, raw)
						}
					} else if body.Thinking.ClearThinking != nil {
						t.Errorf("%s thinking %q effort %q: clear_thinking = %v, want absent (%s)", spec.name, thinking, effort, *body.Thinking.ClearThinking, raw)
					}
				}
				if body.MaxTokens != nil || body.Tools != nil || body.ToolStream != nil {
					t.Errorf("%s thinking %q effort %q: unexpected request members: %s", spec.name, thinking, effort, raw)
				}
			}
		}
	}
}

// Tools stay in the prompt under NoTools with tool_choice none, tool calls
// stream when the model supports tool_stream, and the output cap goes in
// max_tokens. The body is byte-stable from call to call for prompt caching.
func TestBuildToolsNoToolsAndOutputCap(t *testing.T) {
	p := protocol(t)
	tools := p.EncodeTools([]llm.Tool{{Name: "get_weather", Description: "weather", Parameters: json.RawMessage(`{"type":"object"}`)}})
	names := []string{
		"glm-5.4", "glm-5.3-flash", "glm-5.3", "glm-5.2", "glm-5.1",
		"glm-5-turbo", "glm-5", "glm-4.7-flash", "glm-4.7-flashx", "glm-4.7",
	}
	for _, name := range names {
		m := model(p, name)
		r := userRequest(p, llm.Request{Tools: tools, MaxOutputTokens: 512})
		body, raw, _ := build(t, p, m, r)
		if len(body.Tools) != 1 {
			t.Errorf("%s: tools = %d, want 1", name, len(body.Tools))
		}
		if len(body.ToolChoice) != 0 {
			t.Errorf("%s: tool_choice = %s, want none sent", name, body.ToolChoice)
		}
		if body.ToolStream == nil || !*body.ToolStream {
			t.Errorf("%s: tool_stream = %v, want true", name, body.ToolStream)
		}
		if body.MaxTokens == nil || *body.MaxTokens != 512 {
			t.Errorf("%s: max_tokens = %v, want 512", name, body.MaxTokens)
		}
		_, again, _ := build(t, p, m, r)
		if !bytes.Equal(raw, again) {
			t.Errorf("%s: body changed between builds:\n%s\n%s", name, raw, again)
		}

		noTools := r
		noTools.NoTools = true
		body, raw, _ = build(t, p, m, noTools)
		if len(body.Tools) != 1 {
			t.Errorf("%s NoTools: tools dropped (%s)", name, raw)
		}
		if string(body.ToolChoice) != `"none"` {
			t.Errorf("%s NoTools: tool_choice = %s, want \"none\"", name, body.ToolChoice)
		}

		body, raw, _ = build(t, p, m, userRequest(p, llm.Request{}))
		if len(body.Tools) != 0 || len(body.ToolChoice) != 0 || body.ToolStream != nil || body.MaxTokens != nil {
			t.Errorf("%s without tools or cap: unexpected members: %s", name, raw)
		}
	}
}

// A stream in the shape Zhipu documents: reasoning_content first, visible
// text, then a tool call split over chunks, and usage on the last chunk.
const toolCallStream = `data: {"id":"chatcmpl-1","created":1792033969,"model":"glm-5.4","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Let me think "},"finish_reason":null}]}

data: {"id":"chatcmpl-1","created":1792033969,"model":"glm-5.4","choices":[{"index":0,"delta":{"reasoning_content":"about the weather."},"finish_reason":null}]}

data: {"id":"chatcmpl-1","created":1792033969,"model":"glm-5.4","choices":[{"index":0,"delta":{"content":"Checking."},"finish_reason":null}]}

data: {"id":"chatcmpl-1","created":1792033969,"model":"glm-5.4","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"location\":"}}]},"finish_reason":null}]}

data: {"id":"chatcmpl-1","created":1792033969,"model":"glm-5.4","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]},"finish_reason":"tool_calls"}]}

data: {"id":"chatcmpl-1","created":1792033969,"model":"glm-5.4","choices":[],"usage":{"prompt_tokens":42,"completion_tokens":17,"total_tokens":59,"prompt_tokens_details":{"cached_tokens":10}}}

data: [DONE]
`

func TestParseAndEncodeThinking(t *testing.T) {
	p := protocol(t)
	var shown strings.Builder
	reply, err := p.Parse(llm.NewEvents(strings.NewReader(toolCallStream)), func(s string) { shown.WriteString(s) })
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if shown.String() != "Checking." {
		t.Errorf("onText = %q, want only visible text %q", shown.String(), "Checking.")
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
	if call.ID != "call_1" || call.Name != "get_weather" || call.Arguments != `{"location":"Paris"}` {
		t.Errorf("tool call = %+v", call)
	}
	if reply.Usage != (llm.Usage{Input: 42, Cached: 10, Output: 17}) {
		t.Errorf("Usage = %+v, want input 42 cached 10 output 17", reply.Usage)
	}
	var thinking string
	if err := json.Unmarshal(reply.Replay, &thinking); err != nil {
		t.Fatalf("Replay %q is not a JSON string: %v", reply.Replay, err)
	}
	if thinking != "Let me think about the weather." {
		t.Errorf("Replay thinking = %q", thinking)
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
	if sent.ReasoningContent == nil || *sent.ReasoningContent != thinking {
		t.Errorf("reasoning_content = %v, want the thinking back (%s)", sent.ReasoningContent, encoded.Body)
	}
	if len(sent.ToolCalls) != 1 || sent.ToolCalls[0].Function.Name != "get_weather" {
		t.Errorf("tool_calls = %s, want the call sent back", encoded.Body)
	}

	// Images use GLM's image_url content part with a data URL.
	encoded = p.Encode(llm.Message{Role: "user", Content: "describe", Images: []llm.Image{{Type: "image/png", Data: []byte("png")}}})
	var parts struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
	}
	if err := json.Unmarshal(encoded.Body, &parts); err != nil {
		t.Fatalf("image Encode body %q: %v", encoded.Body, err)
	}
	found := false
	for _, part := range parts.Content {
		if part.Type == "image_url" && part.ImageURL != nil && strings.HasPrefix(part.ImageURL.URL, "data:image/png;base64,") {
			found = true
		}
	}
	if !found {
		t.Errorf("content = %s, want an image_url data part", encoded.Body)
	}
}

func TestCheckAndCards(t *testing.T) {
	p := protocol(t)
	names := []string{
		"glm-5.4", "glm-5.3-flash", "glm-5.3", "glm-5.2", "glm-5.1",
		"glm-5-turbo", "glm-5", "glm-4.7-flash", "glm-4.7-flashx", "glm-4.7",
	}
	for _, name := range names {
		card, ok := llm.CardOf(name)
		if !ok {
			t.Errorf("card %q is not registered", name)
			continue
		}
		if card.Protocol != "glm" {
			t.Errorf("%s: card protocol = %q, want glm", name, card.Protocol)
		}
		for _, thinking := range []string{"", "adaptive", "off"} {
			m := model(p, name)
			m.Thinking = thinking
			if err := p.Check(m); err != nil {
				t.Errorf("%s thinking %q: Check = %v, want nil", name, thinking, err)
			}
		}
		m := model(p, name)
		m.Thinking = "banana"
		if err := p.Check(m); err == nil {
			t.Errorf("%s thinking banana: Check = nil, want error", name)
		}
	}
}
