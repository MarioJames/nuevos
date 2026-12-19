package qwen_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	_ "github.com/MarioJames/nuevos/models/qwen"
	"github.com/MarioJames/nuevos/platform/llm"
)

func TestWireAndCheck(t *testing.T) {
	p, ok := llm.Named("qwen")
	if !ok {
		t.Fatal("qwen protocol is not registered")
	}
	if got := p.Wire(); got != llm.WireChat {
		t.Fatalf("Wire() = %q, want %q", got, llm.WireChat)
	}
	for _, c := range llm.Cards() {
		if c.Protocol != "qwen" {
			continue
		}
		m := llm.Model{Protocol: p, Name: c.ID, BaseURL: c.BaseURL, Thinking: c.Thinking, Effort: c.Effort}
		if err := p.Check(m); err != nil {
			t.Errorf("Check(card %s) = %v, want nil", c.ID, err)
		}
	}
	for _, thinking := range []string{"", "adaptive", "off"} {
		if err := p.Check(llm.Model{Protocol: p, Name: "qwen4-max", Thinking: thinking}); err != nil {
			t.Errorf("Check(thinking=%q) = %v, want nil", thinking, err)
		}
	}
	if err := p.Check(llm.Model{Protocol: p, Name: "qwen4-max", Thinking: "enabled"}); err == nil {
		t.Error("Check(thinking=\"enabled\") = nil, want error")
	}
}

func TestBuildThinkingAndEffort(t *testing.T) {
	p, _ := llm.Named("qwen")
	effort38 := map[string]string{
		"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "xhigh", "xhigh": "xhigh", "max": "xhigh",
	}
	effort4 := map[string]string{
		"": "", "minimal": "low", "low": "low", "medium": "high", "high": "high", "xhigh": "xhigh", "max": "xhigh",
	}
	noEffort := map[string]string{
		"": "", "minimal": "", "low": "", "medium": "", "high": "", "xhigh": "", "max": "",
	}

	cases := []struct {
		model   string
		efforts map[string]string
		mode    string // "hybrid", "none", "forced"
	}{
		{"qwen4-max", effort4, "hybrid"},
		{"qwen4-max-2026-12-01", effort4, "hybrid"},
		{"qwen3.8-max-0902", effort38, "hybrid"},
		{"qwen3.8-flash", effort38, "hybrid"},
		{"qwen3.8-omni-flash", effort38, "hybrid"},
		{"qwen3.7-plus", noEffort, "hybrid"},
		{"qwen3.6-max-preview", noEffort, "hybrid"},
		{"qwen3.5-27b", noEffort, "hybrid"},
		{"qwen3-max", noEffort, "hybrid"},
		{"qwen3.5-omni-plus", noEffort, "none"},
		{"qwen3.5-omni-flash", noEffort, "none"},
		{"qwen3-235b-a22b-thinking-2507", noEffort, "forced"},
	}

	allEfforts := append([]string{""}, llm.Efforts...)
	for _, tc := range cases {
		for _, thinking := range []string{"", "adaptive", "off"} {
			for _, effort := range allEfforts {
				m := llm.Model{Protocol: p, Name: tc.model, APIKey: "k", Thinking: thinking, Effort: effort}
				r := llm.Request{Messages: []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "hi"})}}
				raw1 := bytes.Join(p.Build(m, r).Body, nil)
				raw2 := bytes.Join(p.Build(m, r).Body, nil)
				if !bytes.Equal(raw1, raw2) {
					t.Fatalf("%s thinking=%q effort=%q: non-deterministic body", tc.model, thinking, effort)
				}
				var body map[string]any
				if err := json.Unmarshal(raw1, &body); err != nil {
					t.Fatalf("%s thinking=%q effort=%q: invalid JSON %q: %v", tc.model, thinking, effort, raw1, err)
				}

				gotThinking, hasThinking := body["enable_thinking"]
				gotEffort, hasEffort := body["reasoning_effort"]

				var wantThinking *bool
				wantEffort := ""
				switch tc.mode {
				case "none":
					// Omni models before 3.8 send neither field.
				case "forced":
					tr := true
					wantThinking = &tr
				case "hybrid":
					switch thinking {
					case "off":
						fa := false
						wantThinking = &fa
					case "adaptive":
						tr := true
						wantThinking = &tr
						wantEffort = tc.efforts[effort]
					default:
						wantEffort = tc.efforts[effort]
					}
				}

				if (wantThinking != nil) != hasThinking || (wantThinking != nil && gotThinking != *wantThinking) {
					t.Errorf("%s thinking=%q effort=%q: enable_thinking = (%v, %v), want %v; body=%s",
						tc.model, thinking, effort, gotThinking, hasThinking, wantThinking, raw1)
				}
				if (wantEffort != "") != hasEffort || (wantEffort != "" && gotEffort != wantEffort) {
					t.Errorf("%s thinking=%q effort=%q: reasoning_effort = (%v, %v), want %q; body=%s",
						tc.model, thinking, effort, gotEffort, hasEffort, wantEffort, raw1)
				}
				if _, hasBudget := body["thinking_budget"]; hasBudget {
					t.Errorf("%s thinking=%q effort=%q: unexpected thinking_budget; body=%s",
						tc.model, thinking, effort, raw1)
				}
			}
		}
	}
}

func TestBuildToolsMaxTokensAndImages(t *testing.T) {
	p, _ := llm.Named("qwen")
	tools := p.EncodeTools([]llm.Tool{{
		Name:       "get_time",
		Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`),
	}})
	userMsg := p.Encode(llm.Message{
		Role:    "user",
		Content: "What is this?",
		Images:  []llm.Image{{Type: "image/png", Data: []byte("png")}},
	})
	m := llm.Model{Protocol: p, Name: "qwen4-max", APIKey: "k", Thinking: "off"}
	req := p.Build(m, llm.Request{
		System:          "sys",
		Messages:        []llm.Encoded{userMsg},
		Tools:           tools,
		NoTools:         true,
		MaxOutputTokens: 512,
	})
	if req.Path != "/chat/completions" {
		t.Fatalf("Path = %q, want /chat/completions", req.Path)
	}
	raw := bytes.Join(req.Body, nil)
	var body struct {
		MaxCompletionTokens int64             `json:"max_completion_tokens"`
		Tools               []json.RawMessage `json:"tools"`
		ToolChoice          string            `json:"tool_choice"`
		EnableThinking      *bool             `json:"enable_thinking"`
		Messages            []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	if body.MaxCompletionTokens != 512 {
		t.Errorf("max_completion_tokens = %d, want 512", body.MaxCompletionTokens)
	}
	if len(body.Tools) != 1 || body.ToolChoice != "none" {
		t.Errorf("tools=%d tool_choice=%q, want 1 and none", len(body.Tools), body.ToolChoice)
	}
	if body.EnableThinking == nil || *body.EnableThinking {
		t.Errorf("enable_thinking = %v, want false", body.EnableThinking)
	}
	parts, ok := body.Messages[1].Content.([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("image message content = %#v, want 2 parts", body.Messages[1].Content)
	}
}

func TestParseAndEncodeReplay(t *testing.T) {
	p, _ := llm.Named("qwen")
	// Event shapes follow LobeHub core/streams/qwen.test.ts: reasoning_content,
	// text, a two-chunk tool call (name then arguments), a parallel call with
	// incremental arguments lacking id, finish_reason without [DONE], and usage.
	sse := strings.Join([]string{
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Check "},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"reasoning_content":"both cities."},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"Checking now."},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":null,"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"get_time"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":null,"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"arguments":"{\"city\":\"Beijing\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"get_time","arguments":"{\"city\":\""}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"type":"function","function":{"arguments":"Shanghai\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: {"id":"chatcmpl-1","choices":[],"usage":{"prompt_tokens":120,"completion_tokens":45,"total_tokens":165,"prompt_tokens_details":{"cached_tokens":40}}}`,
		"",
	}, "\n")

	var streamed strings.Builder
	reply, err := p.Parse(llm.NewEvents(strings.NewReader(sse)), func(s string) {
		streamed.WriteString(s)
	})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if streamed.String() != "Checking now." {
		t.Errorf("onText = %q, want %q", streamed.String(), "Checking now.")
	}
	if reply.Content != "Checking now." {
		t.Errorf("Content = %q, want %q", reply.Content, "Checking now.")
	}
	if reply.FinishReason != "tool_calls" {
		t.Errorf("FinishReason = %q, want tool_calls", reply.FinishReason)
	}
	if reply.Usage != (llm.Usage{Input: 120, Cached: 40, Output: 45}) {
		t.Errorf("Usage = %+v, want {120 40 45}", reply.Usage)
	}
	if len(reply.ToolCalls) != 2 {
		t.Fatalf("len(ToolCalls) = %d, want 2: %+v", len(reply.ToolCalls), reply.ToolCalls)
	}
	if reply.ToolCalls[0] != (llm.ToolCall{ID: "call_a", Name: "get_time", Arguments: `{"city":"Beijing"}`}) {
		t.Errorf("ToolCalls[0] = %+v", reply.ToolCalls[0])
	}
	if reply.ToolCalls[1] != (llm.ToolCall{ID: "call_b", Name: "get_time", Arguments: `{"city":"Shanghai"}`}) {
		t.Errorf("ToolCalls[1] = %+v", reply.ToolCalls[1])
	}

	encoded := p.Encode(llm.Message{
		Role:      "assistant",
		Content:   reply.Content,
		ToolCalls: reply.ToolCalls,
		Replay:    reply.Replay,
	})
	var msg struct {
		Role             string  `json:"role"`
		Content          string  `json:"content"`
		ReasoningContent *string `json:"reasoning_content"`
		ToolCalls        []struct {
			ID string `json:"id"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(encoded.Body, &msg); err != nil {
		t.Fatalf("invalid encoded assistant message %q: %v", encoded.Body, err)
	}
	if msg.ReasoningContent == nil || *msg.ReasoningContent != "Check both cities." {
		t.Errorf("reasoning_content = %v, want %q", msg.ReasoningContent, "Check both cities.")
	}
	if len(msg.ToolCalls) != 2 || msg.ToolCalls[0].ID != "call_a" || msg.ToolCalls[1].ID != "call_b" {
		t.Errorf("encoded tool_calls = %+v", msg.ToolCalls)
	}
}
