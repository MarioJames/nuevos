package minimax_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	_ "github.com/MarioJames/nuevos/models/minimax"
	"github.com/MarioJames/nuevos/platform/llm"
)

func protocol(t *testing.T) llm.Protocol {
	t.Helper()
	p, ok := llm.Named("minimax")
	if !ok {
		t.Fatal(`protocol "minimax" is not registered`)
	}
	return p
}

func model(p llm.Protocol, name string) llm.Model {
	return llm.Model{Protocol: p, Name: name, BaseURL: "https://api.minimaxi.com/v1", APIKey: "test"}
}

func body(t *testing.T, p llm.Protocol, m llm.Model, r llm.Request) map[string]any {
	t.Helper()
	req := p.Build(m, r)
	raw := bytes.Join(req.Body, nil)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("Build produced invalid JSON: %v\n%s", err, raw)
	}
	return out
}

func request(p llm.Protocol) llm.Request {
	return llm.Request{
		Messages: []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "hi"})},
		Tools:    p.EncodeTools([]llm.Tool{{Name: "calc"}}),
	}
}

// Always-thinking models (version >= 3.1) take reasoning_effort,
// never a thinking member, and their output limit is max_completion_tokens.
func TestBuildAlwaysThinkingEfforts(t *testing.T) {
	p := protocol(t)
	want := map[string]string{
		"":        "",
		"minimal": "low",
		"low":     "low",
		"medium":  "medium",
		"high":    "high",
		"xhigh":   "xhigh",
		"max":     "max",
	}
	for _, name := range []string{"MiniMax-M4", "MiniMax-M4.1", "MiniMax-M5", "MiniMax-M4-highspeed"} {
		for _, effort := range append([]string{""}, llm.Efforts...) {
			for _, thinking := range []string{"", "adaptive", "off"} {
				m := model(p, name)
				m.Effort, m.Thinking = effort, thinking
				r := request(p)
				r.MaxOutputTokens = 512
				out := body(t, p, m, r)
				label := name + " " + effort + "/" + thinking
				// An explicit effort wins over thinking off; thinking
				// off alone asks for the cheapest accepted level.
				got, wantEffort := out["reasoning_effort"], want[effort]
				if effort == "" && thinking == "off" {
					wantEffort = "low"
				}
				if wantEffort == "" {
					if _, present := out["reasoning_effort"]; present {
						t.Errorf("%s: reasoning_effort = %v, want absent", label, got)
					}
				} else if got != wantEffort {
					t.Errorf("%s: reasoning_effort = %v, want %q", label, got, wantEffort)
				}
				if _, ok := out["thinking"]; ok {
					t.Errorf("%s: thinking member sent to an always-thinking model", label)
				}
				if got := out["max_completion_tokens"]; got != float64(512) {
					t.Errorf("%s: max_completion_tokens = %v, want 512", label, got)
				}
				if _, ok := out["max_tokens"]; ok {
					t.Errorf("%s: max_tokens sent instead of max_completion_tokens", label)
				}
				if out["reasoning_split"] != true {
					t.Errorf("%s: reasoning_split = %v, want true", label, out["reasoning_split"])
				}
			}
		}
	}
}

// Without a per-request cap, no limit member is sent.
func TestBuildNoCapSendsNoLimit(t *testing.T) {
	p := protocol(t)
	for _, name := range []string{"MiniMax-M4", "MiniMax-M3", "MiniMax-M2.7", "M2-her"} {
		out := body(t, p, model(p, name), request(p))
		for _, key := range []string{"max_tokens", "max_completion_tokens", "reasoning_effort", "tool_choice"} {
			if _, ok := out[key]; ok {
				t.Errorf("%s: %s = %v, want absent", name, key, out[key])
			}
		}
	}
}

// M3 toggles thinking with the thinking member and has no effort.
func TestBuildM3Thinking(t *testing.T) {
	p := protocol(t)
	cases := []struct {
		thinking string
		want     any // nil means the member must be absent
	}{
		{"", nil},
		{"adaptive", map[string]any{"type": "adaptive"}},
		{"off", map[string]any{"type": "disabled"}},
	}
	for _, name := range []string{"MiniMax-M3", "MiniMax-M3-highspeed"} {
		for _, c := range cases {
			m := model(p, name)
			m.Effort, m.Thinking = "max", c.thinking // effort must be ignored
			r := request(p)
			r.MaxOutputTokens = 512
			out := body(t, p, m, r)
			if _, ok := out["reasoning_effort"]; ok {
				t.Errorf("%s thinking %q: reasoning_effort sent to M3 model", name, c.thinking)
			}
			got, ok := out["thinking"]
			if c.want == nil {
				if ok {
					t.Errorf("%s thinking %q: thinking = %v, want absent", name, c.thinking, got)
				}
			} else if !ok || !equalJSON(got, c.want) {
				t.Errorf("%s thinking %q: thinking = %v, want %v", name, c.thinking, got, c.want)
			}
			if got := out["max_completion_tokens"]; got != float64(512) {
				t.Errorf("%s thinking %q: max_completion_tokens = %v, want 512", name, c.thinking, got)
			}
		}
	}
}

// Legacy models take max_tokens and the thinking member, no effort.
func TestBuildLegacyLimits(t *testing.T) {
	p := protocol(t)
	for _, name := range []string{"MiniMax-M2.7", "MiniMax-M2.5-highspeed", "M2-her"} {
		m := model(p, name)
		m.Effort, m.Thinking = "high", "off"
		r := request(p)
		r.MaxOutputTokens = 512
		out := body(t, p, m, r)
		if got := out["max_tokens"]; got != float64(512) {
			t.Errorf("%s: max_tokens = %v, want 512", name, got)
		}
		if _, ok := out["max_completion_tokens"]; ok {
			t.Errorf("%s: max_completion_tokens sent instead of max_tokens", name)
		}
		if _, ok := out["reasoning_effort"]; ok {
			t.Errorf("%s: reasoning_effort sent to a model without effort", name)
		}
		if !equalJSON(out["thinking"], map[string]any{"type": "disabled"}) {
			t.Errorf("%s: thinking = %v, want disabled", name, out["thinking"])
		}
	}
}

func TestBuildToolsAndNoTools(t *testing.T) {
	p := protocol(t)
	m := model(p, "MiniMax-M4")

	out := body(t, p, m, request(p))
	if _, ok := out["tools"]; !ok {
		t.Error("tools missing from request")
	}
	if _, ok := out["tool_choice"]; ok {
		t.Error("tool_choice sent without NoTools")
	}

	r := request(p)
	r.NoTools = true
	out = body(t, p, m, r)
	if _, ok := out["tools"]; !ok {
		t.Error("tools missing from NoTools request")
	}
	if got := out["tool_choice"]; got != "none" {
		t.Errorf("tool_choice = %v, want none", got)
	}
}

func TestBuildMemberOrderStable(t *testing.T) {
	p := protocol(t)
	m := model(p, "MiniMax-M2.7")
	m.Effort, m.Thinking = "high", "adaptive"
	r := request(p)
	r.MaxOutputTokens, r.NoTools = 512, true
	first := bytes.Join(p.Build(m, r).Body, nil)
	second := bytes.Join(p.Build(m, r).Body, nil)
	if !bytes.Equal(first, second) {
		t.Errorf("body changed between calls:\n%s\n%s", first, second)
	}
}

func TestCheck(t *testing.T) {
	p := protocol(t)
	for _, name := range []string{"MiniMax-M4", "MiniMax-M3.1-Flash", "MiniMax-M3", "MiniMax-M2.7", "M2-her"} {
		for _, thinking := range []string{"", "adaptive", "off"} {
			m := model(p, name)
			m.Thinking = thinking
			if err := p.Check(m); err != nil {
				t.Errorf("%s thinking %q: %v", name, thinking, err)
			}
		}
		m := model(p, name)
		m.Thinking = "enabled"
		if err := p.Check(m); err == nil {
			t.Errorf("%s thinking %q: want error", name, "enabled")
		}
	}
}

func equalJSON(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ab, bb)
}

func streamReply(t *testing.T, p llm.Protocol, sse string) (llm.Reply, []string) {
	t.Helper()
	var visible []string
	reply, err := p.Parse(llm.NewEvents(strings.NewReader(sse)), func(s string) { visible = append(visible, s) })
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return reply, visible
}

func encodeAssistant(t *testing.T, p llm.Protocol, m llm.Message) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(p.Encode(m).Body, &out); err != nil {
		t.Fatalf("Encode produced invalid JSON: %v", err)
	}
	return out
}

// M4-style stream: thinking in reasoning_content, then a tool call
// whose arguments arrive in two fragments.
func TestParseReasoningContent(t *testing.T) {
	p := protocol(t)
	sse := "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"look up \",\"content\":null},\"finish_reason\":null}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"the weather\"},\"finish_reason\":null}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"get_weather\",\"arguments\":\"{\\\"location\\\":\"}}]},\"finish_reason\":null}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\" \\\"SF\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n" +
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":20,\"prompt_tokens_details\":{\"cached_tokens\":4}}}\n" +
		"data: [DONE]\n"
	reply, visible := streamReply(t, p, sse)
	if len(visible) != 0 {
		t.Errorf("onText got %q, want only answer text (none here)", visible)
	}
	if reply.FinishReason != "tool_calls" {
		t.Errorf("FinishReason = %q, want tool_calls", reply.FinishReason)
	}
	if len(reply.ToolCalls) != 1 || reply.ToolCalls[0].Name != "get_weather" ||
		reply.ToolCalls[0].Arguments != `{"location": "SF"}` {
		t.Errorf("ToolCalls = %+v", reply.ToolCalls)
	}
	if reply.Usage.Input != 10 || reply.Usage.Cached != 4 || reply.Usage.Output != 20 {
		t.Errorf("Usage = %+v", reply.Usage)
	}
	out := encodeAssistant(t, p, llm.Message{
		Role: "assistant", Content: reply.Content, ToolCalls: reply.ToolCalls, Replay: reply.Replay,
	})
	if got := out["reasoning_content"]; got != "look up the weather" {
		t.Errorf("reasoning_content = %v, want the full thinking text", got)
	}
	if _, ok := out["reasoning_details"]; ok {
		t.Errorf("reasoning_details sent for reasoning_content thinking: %v", out["reasoning_details"])
	}
}

// M2-style stream: thinking in reasoning_details entries.
func TestParseReasoningDetails(t *testing.T) {
	p := protocol(t)
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"\",\"reasoning_details\":[{\"type\":\"reasoning.text\",\"id\":\"reasoning-text-1\",\"format\":\"MiniMax-response-v1\",\"index\":0,\"text\":\"first \"}]},\"finish_reason\":null}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"reasoning_details\":[{\"type\":\"reasoning.text\",\"id\":\"reasoning-text-2\",\"format\":\"MiniMax-response-v1\",\"index\":0,\"text\":\"thought\"}]},\"finish_reason\":null}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n" +
		"data: [DONE]\n"
	reply, visible := streamReply(t, p, sse)
	if strings.Join(visible, "") != "answer" {
		t.Errorf("onText got %q, want answer only", visible)
	}
	if reply.Content != "answer" {
		t.Errorf("Content = %q, want answer", reply.Content)
	}
	out := encodeAssistant(t, p, llm.Message{Role: "assistant", Content: reply.Content, Replay: reply.Replay})
	if _, ok := out["reasoning_content"]; ok {
		t.Errorf("reasoning_content sent for reasoning_details thinking: %v", out["reasoning_content"])
	}
	details, ok := out["reasoning_details"].([]any)
	if !ok || len(details) != 1 {
		t.Fatalf("reasoning_details = %v, want one entry", out["reasoning_details"])
	}
	want := map[string]any{
		"format": "MiniMax-response-v1", "id": "reasoning-text-0",
		"index": float64(0), "text": "first thought", "type": "reasoning.text",
	}
	if !equalJSON(details[0], want) {
		t.Errorf("reasoning_details entry = %v, want %v", details[0], want)
	}
}

func TestParseIncompleteStream(t *testing.T) {
	p := protocol(t)
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":null}]}\n"
	_, err := p.Parse(llm.NewEvents(strings.NewReader(sse)), func(string) {})
	if err == nil {
		t.Error("Parse accepted a stream without a finish reason")
	}
}

func TestParseStreamError(t *testing.T) {
	p := protocol(t)
	sse := "data: {\"error\":{\"message\":\"boom\"}}\n"
	_, err := p.Parse(llm.NewEvents(strings.NewReader(sse)), func(string) {})
	if err == nil {
		t.Error("Parse accepted an error chunk")
	}
}
