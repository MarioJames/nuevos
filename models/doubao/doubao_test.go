package doubao_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	_ "github.com/MarioJames/nuevos/models/doubao"
	"github.com/MarioJames/nuevos/platform/llm"
)

func protocol(t *testing.T) llm.Protocol {
	t.Helper()
	p, ok := llm.Named("doubao")
	if !ok {
		t.Fatal(`protocol "doubao" is not registered`)
	}
	return p
}

func model(p llm.Protocol, name, effort, thinking string) llm.Model {
	return llm.Model{
		Protocol: p, Name: name, BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
		APIKey: "test-key", MaxOutputTokens: 128000, Effort: effort, Thinking: thinking,
	}
}

func userRequest(p llm.Protocol) llm.Request {
	return llm.Request{Messages: []llm.Encoded{p.Encode(llm.Message{Role: "user", Content: "hi"})}}
}

// body builds a request and decodes it, failing on invalid JSON.
func body(t *testing.T, m llm.Model, r llm.Request) map[string]json.RawMessage {
	t.Helper()
	raw := bytes.Join(m.Protocol.Build(m, r).Body, nil)
	if !json.Valid(raw) {
		t.Fatalf("body is not valid JSON: %s", raw)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode body: %v (%s)", err, raw)
	}
	return out
}

func effortOf(t *testing.T, b map[string]json.RawMessage) string {
	t.Helper()
	raw, ok := b["reasoning_effort"]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("decode reasoning_effort: %v", err)
	}
	return s
}

// thinkingOf returns the thinking type, "" when the member is absent.
func thinkingOf(t *testing.T, b map[string]json.RawMessage) string {
	t.Helper()
	raw, ok := b["thinking"]
	if !ok {
		return ""
	}
	var th struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &th); err != nil {
		t.Fatalf("decode thinking: %v", err)
	}
	return th.Type
}

func TestWireAndCheck(t *testing.T) {
	p := protocol(t)
	if p.Wire() != llm.WireChat {
		t.Errorf("Wire() = %q, want %q", p.Wire(), llm.WireChat)
	}
	if p.ReplayBoundToHistory() {
		t.Error("ReplayBoundToHistory() = true, want false")
	}
	// Every card as written must pass Check.
	for _, id := range []string{
		"doubao-seed-2-1-pro-260628", "doubao-seed-2-1-turbo-260628", "doubao-seed-evolving",
		"doubao-seed-2-0-code-preview-260215", "doubao-seed-2-0-lite-260428",
		"doubao-seed-2-0-mini-260428", "doubao-seed-2-0-pro-260215",
	} {
		card, ok := llm.CardOf(id)
		if !ok {
			t.Fatalf("no card for %s", id)
		}
		m := model(p, card.ID, card.Effort, card.Thinking)
		if err := p.Check(m); err != nil {
			t.Errorf("Check(card %s) = %v, want nil", id, err)
		}
		for _, thinking := range []string{"", "adaptive", "off"} {
			if err := p.Check(model(p, id, "", thinking)); err != nil {
				t.Errorf("Check(%s, thinking %q) = %v, want nil", id, thinking, err)
			}
		}
		for _, thinking := range []string{"enabled", "auto", "bogus"} {
			if err := p.Check(model(p, id, "", thinking)); err == nil {
				t.Errorf("Check(%s, thinking %q) = nil, want error", id, thinking)
			}
		}
	}
}

// With thinking on, every effort maps to a level these models accept:
// minimal through high pass through, xhigh and max settle at high.
func TestEffortMappingAdaptive(t *testing.T) {
	p := protocol(t)
	tests := []struct {
		effort     string
		wantEffort string
	}{
		{"", ""},
		{"minimal", "minimal"},
		{"low", "low"},
		{"medium", "medium"},
		{"high", "high"},
		{"xhigh", "high"},
		{"max", "high"},
	}
	for _, name := range []string{"doubao-seed-2-1-pro-260628", "doubao-seed-evolving", "doubao-seed-2-0-pro-260215"} {
		for _, tc := range tests {
			b := body(t, model(p, name, tc.effort, "adaptive"), userRequest(p))
			if got := thinkingOf(t, b); got != "enabled" {
				t.Errorf("%s effort %q: thinking = %q, want enabled", name, tc.effort, got)
			}
			if got := effortOf(t, b); got != tc.wantEffort {
				t.Errorf("%s effort %q: sent effort = %q, want %q", name, tc.effort, got, tc.wantEffort)
			}
			if got := string(b["max_completion_tokens"]); got != "128000" {
				t.Errorf("%s effort %q: max_completion_tokens = %s, want the model cap 128000", name, tc.effort, got)
			}
		}
	}
}

// Thinking "" sends no thinking member, but effort still maps.
func TestThinkingEmptySendsNothing(t *testing.T) {
	p := protocol(t)
	b := body(t, model(p, "doubao-seed-2-1-pro-260628", "xhigh", ""), userRequest(p))
	if _, ok := b["thinking"]; ok {
		t.Errorf("thinking member present, want absent: %s", b["thinking"])
	}
	if got := effortOf(t, b); got != "high" {
		t.Errorf("effort = %q, want high", got)
	}
	b = body(t, model(p, "doubao-seed-2-1-pro-260628", "", ""), userRequest(p))
	if _, ok := b["thinking"]; ok {
		t.Errorf("thinking member present, want absent: %s", b["thinking"])
	}
	if _, ok := b["reasoning_effort"]; ok {
		t.Errorf("reasoning_effort present, want absent: %s", b["reasoning_effort"])
	}
}

// Thinking "off" sends disabled thinking and no reasoning_effort at any
// effort: Ark rejects a non-minimal effort together with disabled thinking.
func TestThinkingOff(t *testing.T) {
	p := protocol(t)
	for _, effort := range append([]string{""}, llm.Efforts...) {
		b := body(t, model(p, "doubao-seed-2-1-pro-260628", effort, "off"), userRequest(p))
		if got := thinkingOf(t, b); got != "disabled" {
			t.Errorf("off effort %q: thinking = %q, want disabled", effort, got)
		}
		if _, ok := b["reasoning_effort"]; ok {
			t.Errorf("off effort %q: reasoning_effort = %s, want absent", effort, b["reasoning_effort"])
		}
	}
}

func TestToolsNoToolsAndMaxTokens(t *testing.T) {
	p := protocol(t)
	tools := p.EncodeTools([]llm.Tool{{Name: "get_weather", Parameters: json.RawMessage(`{"type":"object"}`)}})
	withTools := userRequest(p)
	withTools.Tools = tools

	m := model(p, "doubao-seed-2-1-pro-260628", "", "adaptive")
	b := body(t, m, withTools)
	if _, ok := b["tools"]; !ok {
		t.Errorf("tools absent with tools in the request")
	}
	if _, ok := b["tool_choice"]; ok {
		t.Errorf("tool_choice present without NoTools: %s", b["tool_choice"])
	}
	var modelName string
	if err := json.Unmarshal(b["model"], &modelName); err != nil || modelName != "doubao-seed-2-1-pro-260628" {
		t.Errorf("model = %s, want doubao-seed-2-1-pro-260628", b["model"])
	}

	noTools := withTools
	noTools.NoTools = true
	b = body(t, m, noTools)
	if _, ok := b["tools"]; !ok {
		t.Errorf("tools dropped under NoTools, want them kept")
	}
	if got := string(b["tool_choice"]); got != `"none"` {
		t.Errorf("tool_choice = %s, want none", got)
	}

	capped := withTools
	capped.MaxOutputTokens = 512
	b = body(t, m, capped)
	if got := string(b["max_completion_tokens"]); got != "512" {
		t.Errorf("max_completion_tokens = %s, want 512", got)
	}
	if _, ok := b["max_tokens"]; ok {
		t.Errorf("max_tokens = %s, want absent (the two caps must not be sent together)", b["max_tokens"])
	}

	// Without a per-request cap the model cap is sent, byte for byte stable.
	b = body(t, m, withTools)
	if got := string(b["max_completion_tokens"]); got != "128000" {
		t.Errorf("max_completion_tokens = %s, want the model cap 128000", got)
	}
	first := bytes.Join(m.Protocol.Build(m, withTools).Body, nil)
	second := bytes.Join(m.Protocol.Build(m, withTools).Body, nil)
	if !bytes.Equal(first, second) {
		t.Errorf("body not stable:\n%s\n%s", first, second)
	}
}

func decodeMessage(t *testing.T, raw []byte) map[string]json.RawMessage {
	t.Helper()
	var out map[string]json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode encoded message: %v (%s)", err, raw)
	}
	return out
}

func stringField(t *testing.T, msg map[string]json.RawMessage, key string) string {
	t.Helper()
	raw, ok := msg[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("decode %s: %v", key, err)
	}
	return s
}

// An encrypted-summary model: reasoning fragments, then one chunk with the
// complete cipher, then a tool call. Only visible text reaches onText, and
// Encode sends both the summary and the cipher back with the tool calls.
func TestParseEncryptedThinkingToolCallRoundTrip(t *testing.T) {
	p := protocol(t)
	sse := "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"Need the \"}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"weather.\"}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"\",\"reasoning_content\":\"\",\"encrypted_content\":\"cipher-abc==\"}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"Checking.\"}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"get_weather\",\"arguments\":\"\"}}]}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{\\\"city\\\":\\\"Paris\\\"}\"}}]}}]}\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":42,\"prompt_tokens_details\":{\"cached_tokens\":3}}}\n" +
		"data: [DONE]\n"
	var seen []string
	reply, err := p.Parse(llm.NewEvents(strings.NewReader(sse)), func(s string) { seen = append(seen, s) })
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := strings.Join(seen, ""); got != "Checking." {
		t.Errorf("onText got %q, want only visible text", got)
	}
	if reply.Content != "Checking." {
		t.Errorf("Content = %q", reply.Content)
	}
	if reply.FinishReason != "tool_calls" {
		t.Errorf("FinishReason = %q, want tool_calls", reply.FinishReason)
	}
	if len(reply.ToolCalls) != 1 || reply.ToolCalls[0].ID != "call_1" || reply.ToolCalls[0].Name != "get_weather" || reply.ToolCalls[0].Arguments != `{"city":"Paris"}` {
		t.Errorf("ToolCalls = %+v", reply.ToolCalls)
	}
	if reply.Usage != (llm.Usage{Input: 20, Cached: 3, Output: 42}) {
		t.Errorf("Usage = %+v", reply.Usage)
	}
	if len(reply.Replay) == 0 {
		t.Fatal("Replay is empty, want reasoning and cipher")
	}

	enc := p.Encode(llm.Message{Role: "assistant", Content: reply.Content, ToolCalls: reply.ToolCalls, Replay: reply.Replay})
	msg := decodeMessage(t, enc.Body)
	if got := stringField(t, msg, "reasoning_content"); got != "Need the weather." {
		t.Errorf("reasoning_content = %q, want the summary back", got)
	}
	if got := stringField(t, msg, "encrypted_content"); got != "cipher-abc==" {
		t.Errorf("encrypted_content = %q, want the cipher back unchanged", got)
	}
	if !strings.Contains(string(enc.Body), `"name":"get_weather"`) {
		t.Errorf("encoded assistant body %s lacks the tool call", enc.Body)
	}
}

// A raw-thinking model: reasoning_content fragments and no cipher. Encode
// sends the reasoning text back and no encrypted_content member.
func TestParseRawThinkingRoundTrip(t *testing.T) {
	p := protocol(t)
	sse := "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"Raw \"}}]}\n" +
		"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thought.\",\"content\":\"Done.\"},\"finish_reason\":\"stop\"}]}\n" +
		"data: [DONE]\n"
	var seen []string
	reply, err := p.Parse(llm.NewEvents(strings.NewReader(sse)), func(s string) { seen = append(seen, s) })
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := strings.Join(seen, ""); got != "Done." {
		t.Errorf("onText got %q, want only visible text", got)
	}
	if len(reply.Replay) == 0 {
		t.Fatal("Replay is empty, want the reasoning text")
	}

	enc := p.Encode(llm.Message{Role: "assistant", Content: reply.Content, Replay: reply.Replay})
	msg := decodeMessage(t, enc.Body)
	if got := stringField(t, msg, "reasoning_content"); got != "Raw thought." {
		t.Errorf("reasoning_content = %q, want the raw thinking back", got)
	}
	if _, ok := msg["encrypted_content"]; ok {
		t.Errorf("encrypted_content = %s, want absent for a raw model", msg["encrypted_content"])
	}

	// A legacy replay that is a plain JSON string is the reasoning text.
	enc = p.Encode(llm.Message{Role: "assistant", Content: "x", Replay: llm.MustJSON("legacy text")})
	msg = decodeMessage(t, enc.Body)
	if got := stringField(t, msg, "reasoning_content"); got != "legacy text" {
		t.Errorf("reasoning_content = %q, want legacy text", got)
	}
	if _, ok := msg["encrypted_content"]; ok {
		t.Errorf("encrypted_content = %s, want absent", msg["encrypted_content"])
	}
}

func TestEncodeImage(t *testing.T) {
	p := protocol(t)
	enc := p.Encode(llm.Message{
		Role:    "user",
		Content: "What is this?",
		Images:  []llm.Image{{Type: "image/png", Data: []byte("x")}},
	})
	for _, want := range []string{`"type":"image_url"`, `"url":"data:image/png;base64,eA=="`, `"text":"What is this?"`} {
		if !strings.Contains(string(enc.Body), want) {
			t.Errorf("encoded user body %s lacks %s", enc.Body, want)
		}
	}
}
