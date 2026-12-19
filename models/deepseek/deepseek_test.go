package deepseek

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/platform/llm"
)

func decodeBody(t *testing.T, req llm.HTTPRequest) (string, map[string]any) {
	t.Helper()
	raw := bytes.Join(req.Body, nil)
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("invalid JSON body: %v\n%s", err, raw)
	}
	return string(raw), body
}

func TestBuildEffortAndThinking(t *testing.T) {
	p, ok := llm.Named("deepseek")
	if !ok {
		t.Fatal("deepseek protocol is not registered")
	}
	if p.Wire() != llm.WireChat {
		t.Fatalf("wire = %q, want %q", p.Wire(), llm.WireChat)
	}

	models := []string{"deepseek-flash", "deepseek-v4-pro"}
	wantEffort := map[string]string{
		"":        "",
		"minimal": "low",
		"low":     "low",
		"medium":  "high",
		"high":    "high",
		"xhigh":   "high",
		"max":     "max",
	}

	for _, name := range models {
		for _, effort := range append([]string{""}, llm.Efforts...) {
			for _, tc := range []struct {
				thinking     string
				wantThinking string
				wantEff      string
			}{
				{thinking: "", wantThinking: "", wantEff: wantEffort[effort]},
				{thinking: "adaptive", wantThinking: "enabled", wantEff: wantEffort[effort]},
				{thinking: "off", wantThinking: "disabled", wantEff: ""},
			} {
				m := llm.Model{Protocol: p, Name: name, Effort: effort, Thinking: tc.thinking}
				if err := p.Check(m); err != nil {
					t.Errorf("%s thinking=%q Check error: %v", name, tc.thinking, err)
				}
				r := llm.Request{Messages: []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "hi"})}}
				raw, body := decodeBody(t, p.Build(m, r))

				gotEff, hasEff := body["reasoning_effort"]
				if tc.wantEff == "" {
					if hasEff {
						t.Errorf("%s effort=%q thinking=%q: unexpected reasoning_effort=%v (%s)", name, effort, tc.thinking, gotEff, raw)
					}
				} else if gotEff != tc.wantEff {
					t.Errorf("%s effort=%q thinking=%q: reasoning_effort=%v, want %q (%s)", name, effort, tc.thinking, gotEff, tc.wantEff, raw)
				}

				gotThink, hasThink := body["thinking"]
				if tc.wantThinking == "" {
					if hasThink {
						t.Errorf("%s effort=%q thinking=%q: unexpected thinking=%v (%s)", name, effort, tc.thinking, gotThink, raw)
					}
				} else {
					tm, ok := gotThink.(map[string]any)
					if !ok || tm["type"] != tc.wantThinking || len(tm) != 1 {
						t.Errorf("%s effort=%q thinking=%q: thinking=%v, want {type:%q} (%s)", name, effort, tc.thinking, gotThink, tc.wantThinking, raw)
					}
				}
			}
		}
	}

	if err := p.Check(llm.Model{Name: "deepseek-flash", Thinking: "budget"}); err == nil {
		t.Error("Check accepted unsupported thinking value")
	}
}

func TestBuildRequestOptions(t *testing.T) {
	p, _ := llm.Named("deepseek")
	m := llm.Model{Protocol: p, Name: "deepseek-flash", Effort: "high", Thinking: "adaptive", MaxOutputTokens: 393216}
	tools := p.EncodeTools([]llm.Tool{{
		Name:        "lookup",
		Description: "Look up docs",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
	}})
	base := llm.Request{
		System:   "You are helpful.",
		Messages: []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "find docs"})},
		Tools:    tools,
	}

	t.Run("tools and max output tokens", func(t *testing.T) {
		r := base
		r.MaxOutputTokens = 512
		raw, body := decodeBody(t, p.Build(m, r))
		if _, bad := body["max_completion_tokens"]; bad {
			t.Fatalf("unexpected max_completion_tokens in %s", raw)
		}
		if body["max_tokens"] != float64(512) {
			t.Fatalf("max_tokens = %v, want 512 (%s)", body["max_tokens"], raw)
		}
		if _, hasTools := body["tools"]; !hasTools {
			t.Fatalf("tools missing in %s", raw)
		}
		if _, hasChoice := body["tool_choice"]; hasChoice {
			t.Fatalf("unexpected tool_choice in %s", raw)
		}
	})

	t.Run("NoTools keeps tools and forbids calls", func(t *testing.T) {
		r := base
		r.NoTools = true
		raw, body := decodeBody(t, p.Build(m, r))
		if _, hasTools := body["tools"]; !hasTools {
			t.Fatalf("tools missing in %s", raw)
		}
		if body["tool_choice"] != "none" {
			t.Fatalf("tool_choice = %v, want none (%s)", body["tool_choice"], raw)
		}
	})

	t.Run("member order is stable", func(t *testing.T) {
		r := base
		r.MaxOutputTokens = 512
		r.NoTools = true
		first, _ := decodeBody(t, p.Build(m, r))
		second, _ := decodeBody(t, p.Build(m, r))
		if first != second {
			t.Fatalf("body differs across calls:\n1: %s\n2: %s", first, second)
		}
	})

	t.Run("zero request cap omits max_tokens", func(t *testing.T) {
		raw, body := decodeBody(t, p.Build(m, base))
		if _, has := body["max_tokens"]; has {
			t.Fatalf("unexpected max_tokens when Request.MaxOutputTokens is 0: %s", raw)
		}
	})
}

func TestParseThinkingToolCallAndReplay(t *testing.T) {
	p, _ := llm.Named("deepseek")
	stream := strings.Join([]string{
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{"role":"assistant","content":"","reasoning_content":"Need docs "},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{"reasoning_content":"first."},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{"content":"Checking."},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"thinking\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"deepseek-flash","choices":[],"usage":{"prompt_tokens":1500,"completion_tokens":52,"total_tokens":1552,"prompt_tokens_details":{"cached_tokens":1408}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	var visible strings.Builder
	reply, err := p.Parse(llm.NewEvents(strings.NewReader(stream)), func(s string) {
		visible.WriteString(s)
	})
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if visible.String() != "Checking." || reply.Content != "Checking." {
		t.Fatalf("visible=%q content=%q, want Checking.", visible.String(), reply.Content)
	}
	if reply.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", reply.FinishReason)
	}
	if len(reply.ToolCalls) != 1 || reply.ToolCalls[0].ID != "call_1" || reply.ToolCalls[0].Name != "lookup" || reply.ToolCalls[0].Arguments != `{"q":"thinking"}` {
		t.Fatalf("unexpected tool calls: %+v", reply.ToolCalls)
	}
	if reply.Usage != (llm.Usage{Input: 1500, Cached: 1408, Output: 52}) {
		t.Fatalf("usage = %+v, want {Input:1500 Cached:1408 Output:52}", reply.Usage)
	}

	enc := p.Encode(llm.Message{
		Role:      "assistant",
		Content:   reply.Content,
		ToolCalls: reply.ToolCalls,
		Replay:    reply.Replay,
	})
	var msg map[string]any
	if err := json.Unmarshal(enc.Body, &msg); err != nil {
		t.Fatalf("invalid encoded message: %v\n%s", err, enc.Body)
	}
	if msg["reasoning_content"] != "Need docs first." {
		t.Fatalf("reasoning_content = %#v, want %q", msg["reasoning_content"], "Need docs first.")
	}

	// Assistant messages without replay must still carry empty reasoning_content
	// because DeepSeek rejects turns that omit it in thinking mode.
	empty := p.Encode(llm.Message{Role: "assistant", Content: "ok"})
	var emptyMsg map[string]any
	if err := json.Unmarshal(empty.Body, &emptyMsg); err != nil {
		t.Fatalf("invalid encoded empty message: %v\n%s", err, empty.Body)
	}
	if v, has := emptyMsg["reasoning_content"]; !has || v != "" {
		t.Fatalf("empty assistant reasoning_content = %#v (present=%v), want \"\"", v, has)
	}
}
