package anthropic_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	_ "github.com/MarioJames/nuevos/models/anthropic"
	"github.com/MarioJames/nuevos/platform/llm"
)

func protocol(t *testing.T) llm.Protocol {
	t.Helper()
	p, ok := llm.Named("claude")
	if !ok {
		t.Fatal(`protocol "claude" is not registered`)
	}
	return p
}

func model(p llm.Protocol, name, effort, thinking string) llm.Model {
	return llm.Model{
		Protocol: p, Name: name, BaseURL: "https://api.anthropic.com",
		APIKey: "test-key", MaxOutputTokens: 128000, Effort: effort, Thinking: thinking,
	}
}

func userRequest(p llm.Protocol) llm.Request {
	return llm.Request{Messages: []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "hi"})}}
}

// body builds a request and decodes it, failing on invalid JSON.
func body(t *testing.T, m llm.Model, r llm.Request) (map[string]json.RawMessage, []byte) {
	t.Helper()
	req := m.Protocol.Build(m, r)
	raw := bytes.Join(req.Body, nil)
	if !json.Valid(raw) {
		t.Fatalf("body is not valid JSON: %s", raw)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode body: %v (%s)", err, raw)
	}
	for _, banned := range []string{"budget_tokens", "temperature", "top_p", "top_k"} {
		if bytes.Contains(raw, []byte(`"`+banned+`"`)) {
			t.Errorf("body carries %q, which must never be sent: %s", banned, raw)
		}
	}
	return out, raw
}

func effortOf(t *testing.T, b map[string]json.RawMessage) string {
	t.Helper()
	raw, ok := b["output_config"]
	if !ok {
		return ""
	}
	var oc struct {
		Effort string `json:"effort"`
	}
	if err := json.Unmarshal(raw, &oc); err != nil {
		t.Fatalf("decode output_config: %v", err)
	}
	return oc.Effort
}

// thinkingOf returns the thinking type, "" when the member is absent.
func thinkingOf(t *testing.T, b map[string]json.RawMessage) string {
	t.Helper()
	raw, ok := b["thinking"]
	if !ok {
		return ""
	}
	var th map[string]json.RawMessage
	if err := json.Unmarshal(raw, &th); err != nil {
		t.Fatalf("decode thinking: %v", err)
	}
	var typ string
	if err := json.Unmarshal(th["type"], &typ); err != nil {
		t.Fatalf("decode thinking.type: %v", err)
	}
	return typ
}

func TestWireAndCheck(t *testing.T) {
	p := protocol(t)
	if p.Wire() != llm.WireAnthropic {
		t.Errorf("Wire() = %q, want %q", p.Wire(), llm.WireAnthropic)
	}
	if !p.ReplayBoundToHistory() {
		t.Error("ReplayBoundToHistory() = false, want true")
	}
	for _, name := range []string{"claude-fable-5-2", "claude-sonnet-5-5", "claude-opus-4-6", "claude-opus-6-1"} {
		for _, thinking := range []string{"", "adaptive", "off"} {
			if err := p.Check(model(p, name, "", thinking)); err != nil {
				t.Errorf("Check(%s, thinking %q) = %v, want nil", name, thinking, err)
			}
		}
	}
}

// With adaptive thinking, effort minimal maps to low and xhigh is lowered
// only on the two models that lack it.
func TestEffortMappingAdaptive(t *testing.T) {
	p := protocol(t)
	tests := []struct {
		name       string
		effort     string
		wantEffort string
	}{
		{"claude-fable-5-2", "", ""},
		{"claude-fable-5-2", "minimal", "low"},
		{"claude-fable-5-2", "low", "low"},
		{"claude-fable-5-2", "medium", "medium"},
		{"claude-fable-5-2", "high", "high"},
		{"claude-fable-5-2", "xhigh", "xhigh"},
		{"claude-fable-5-2", "max", "max"},
		{"claude-opus-4-6", "minimal", "low"},
		{"claude-opus-4-6", "xhigh", "high"},
		{"claude-opus-4-6", "max", "max"},
		{"claude-sonnet-4-6", "xhigh", "high"},
		{"claude-sonnet-5", "xhigh", "xhigh"},
		{"claude-opus-6-1", "xhigh", "xhigh"},
	}
	for _, tc := range tests {
		b, _ := body(t, model(p, tc.name, tc.effort, "adaptive"), userRequest(p))
		if got := thinkingOf(t, b); got != "adaptive" {
			t.Errorf("%s effort %q: thinking = %q, want adaptive", tc.name, tc.effort, got)
		}
		if got := effortOf(t, b); got != tc.wantEffort {
			t.Errorf("%s effort %q: sent effort = %q, want %q", tc.name, tc.effort, got, tc.wantEffort)
		}
	}
}

// Thinking "" sends no thinking member, but effort still maps.
func TestThinkingEmptySendsNothing(t *testing.T) {
	p := protocol(t)
	b, _ := body(t, model(p, "claude-opus-4-8", "xhigh", ""), userRequest(p))
	if _, ok := b["thinking"]; ok {
		t.Errorf("thinking member present, want absent: %s", b["thinking"])
	}
	if got := effortOf(t, b); got != "xhigh" {
		t.Errorf("effort = %q, want xhigh", got)
	}
}

// Thinking "off" (the short helper calls) must be accepted on every model:
// omitted with low effort on always-thinking models, between_tools on
// Sonnet 5.5, disabled lowered to high where disabled only holds up to
// high, and plain disabled elsewhere.
func TestThinkingOff(t *testing.T) {
	p := protocol(t)
	tests := []struct {
		name       string
		effort     string
		wantThink  string // "" means the member must be absent
		wantEffort string
	}{
		{"claude-fable-5-2", "", "", "low"},
		{"claude-fable-5", "minimal", "", "low"},
		{"claude-fable-5-1", "max", "", "max"},
		{"claude-opus-5-5", "", "", "low"},
		{"claude-opus-5-5", "medium", "", "medium"},
		{"claude-sonnet-5-5", "", "between_tools", ""},
		{"claude-sonnet-5-5", "minimal", "between_tools", "low"},
		{"claude-sonnet-5-5", "xhigh", "between_tools", "high"},
		{"claude-sonnet-5-5", "max", "between_tools", "high"},
		{"claude-opus-5", "", "disabled", ""},
		{"claude-opus-5", "xhigh", "disabled", "high"},
		{"claude-opus-5", "max", "disabled", "high"},
		{"claude-opus-5", "medium", "disabled", "medium"},
		{"claude-haiku-5-5", "xhigh", "disabled", "high"},
		{"claude-haiku-5-5", "max", "disabled", "high"},
		{"claude-opus-4-8", "max", "disabled", "max"},
		{"claude-opus-4-7", "", "disabled", ""},
		{"claude-sonnet-5", "max", "disabled", "max"},
		{"claude-opus-4-6", "xhigh", "disabled", "high"},
		{"claude-sonnet-4-6", "", "disabled", ""},
		// Unknown future ids follow the newest model of their family.
		{"claude-opus-6-1", "", "", "low"},
		{"claude-sonnet-6", "max", "between_tools", "high"},
		{"claude-haiku-6-5", "max", "disabled", "high"},
		{"claude-fable-6", "", "", "low"},
	}
	for _, tc := range tests {
		b, raw := body(t, model(p, tc.name, tc.effort, "off"), userRequest(p))
		if tc.wantThink == "" {
			if _, ok := b["thinking"]; ok {
				t.Errorf("%s off effort %q: thinking = %s, want absent (%s)", tc.name, tc.effort, b["thinking"], raw)
			}
		} else if got := thinkingOf(t, b); got != tc.wantThink {
			t.Errorf("%s off effort %q: thinking = %q, want %q", tc.name, tc.effort, got, tc.wantThink)
		}
		if got := effortOf(t, b); got != tc.wantEffort {
			t.Errorf("%s off effort %q: sent effort = %q, want %q", tc.name, tc.effort, got, tc.wantEffort)
		}
	}
}

// between_tools carries no other field, and the body is the same byte for
// byte when built again (prompt caching).
func TestBetweenToolsShapeAndStableBody(t *testing.T) {
	p := protocol(t)
	m := model(p, "claude-sonnet-5-5", "max", "off")
	b, _ := body(t, m, userRequest(p))
	var th map[string]json.RawMessage
	if err := json.Unmarshal(b["thinking"], &th); err != nil {
		t.Fatal(err)
	}
	if len(th) != 1 {
		t.Errorf("thinking = %s, want only the type field", b["thinking"])
	}
	first := bytes.Join(m.Protocol.Build(m, userRequest(p)).Body, nil)
	second := bytes.Join(m.Protocol.Build(m, userRequest(p)).Body, nil)
	if !bytes.Equal(first, second) {
		t.Errorf("body not stable:\n%s\n%s", first, second)
	}
}

func TestToolsNoToolsAndMaxTokens(t *testing.T) {
	p := protocol(t)
	tools := p.EncodeTools([]llm.Tool{{Name: "get_weather", Parameters: json.RawMessage(`{"type":"object"}`)}})
	withTools := userRequest(p)
	withTools.Tools = tools

	m := model(p, "claude-fable-5-2", "", "adaptive")
	b, _ := body(t, m, withTools)
	if _, ok := b["tools"]; !ok {
		t.Errorf("tools absent with tools in the request")
	}
	if _, ok := b["tool_choice"]; ok {
		t.Errorf("tool_choice present without NoTools: %s", b["tool_choice"])
	}
	var modelName string
	if err := json.Unmarshal(b["model"], &modelName); err != nil || modelName != "claude-fable-5-2" {
		t.Errorf("model = %s, want claude-fable-5-2", b["model"])
	}

	noTools := withTools
	noTools.NoTools = true
	b, _ = body(t, m, noTools)
	if _, ok := b["tools"]; !ok {
		t.Errorf("tools dropped under NoTools, want them kept")
	}
	if got := string(b["tool_choice"]); got != `{"type":"none"}` {
		t.Errorf("tool_choice = %s, want none", got)
	}

	capped := userRequest(p)
	capped.MaxOutputTokens = 512
	b, _ = body(t, m, capped)
	if got := string(b["max_tokens"]); got != "512" {
		t.Errorf("max_tokens = %s, want 512", got)
	}
	b, _ = body(t, m, userRequest(p))
	if got := string(b["max_tokens"]); got != "128000" {
		t.Errorf("max_tokens = %s, want the model cap 128000", got)
	}
}

// A stream with a thinking block, text and a tool call: only text reaches
// onText, the thinking goes to Replay, and Encode sends it back.
func TestParseThinkingToolCallRoundTrip(t *testing.T) {
	p := protocol(t)
	sse := `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude-fable-5-2","stop_reason":null,"usage":{"input_tokens":20,"cache_read_input_tokens":3,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Need the "}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-abc"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Checking now."}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: content_block_start
data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_9","name":"get_weather","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Paris\"}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":2}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":42}}

event: message_stop
data: {"type":"message_stop"}

`
	var seen []string
	reply, err := p.Parse(llm.NewEvents(strings.NewReader(sse)), func(s string) { seen = append(seen, s) })
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := strings.Join(seen, ""); got != "Checking now." {
		t.Errorf("onText got %q, want only visible text", got)
	}
	if reply.Content != "Checking now." {
		t.Errorf("Content = %q", reply.Content)
	}
	if reply.FinishReason != "tool_calls" {
		t.Errorf("FinishReason = %q, want tool_calls", reply.FinishReason)
	}
	if len(reply.ToolCalls) != 1 || reply.ToolCalls[0].ID != "toolu_9" || reply.ToolCalls[0].Name != "get_weather" || reply.ToolCalls[0].Arguments != `{"city":"Paris"}` {
		t.Errorf("ToolCalls = %+v", reply.ToolCalls)
	}
	if reply.Usage != (llm.Usage{Input: 23, Cached: 3, Output: 42}) {
		t.Errorf("Usage = %+v", reply.Usage)
	}
	if len(reply.Replay) == 0 || !strings.Contains(string(reply.Replay), `"thinking"`) || !strings.Contains(string(reply.Replay), "sig-abc") {
		t.Fatalf("Replay = %s, want the thinking block with its signature", reply.Replay)
	}

	enc := p.Encode(llm.Message{Role: "assistant", Content: reply.Content, ToolCalls: reply.ToolCalls, Replay: reply.Replay})
	for _, want := range []string{`"type":"thinking"`, `"signature":"sig-abc"`, `"type":"tool_use"`, `"name":"get_weather"`} {
		if !strings.Contains(string(enc.Body), want) {
			t.Errorf("encoded assistant body %s lacks %s", enc.Body, want)
		}
	}
}
