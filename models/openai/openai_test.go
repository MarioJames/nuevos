package openai_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	_ "github.com/MarioJames/nuevos/models/openai"
	"github.com/MarioJames/nuevos/platform/llm"
)

func protocol(t *testing.T) llm.Protocol {
	t.Helper()
	p, ok := llm.Named("openai")
	if !ok {
		t.Fatal(`protocol "openai" is not registered`)
	}
	return p
}

func model(p llm.Protocol, name, effort, thinking string) llm.Model {
	return llm.Model{
		Protocol: p, Name: name, BaseURL: "https://api.openai.com/v1",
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
	return out, raw
}

// reasoningEffort returns the effort in the reasoning member, and whether
// the member is present. The member must hold only the effort.
func reasoningEffort(t *testing.T, b map[string]json.RawMessage) (string, bool) {
	t.Helper()
	raw, ok := b["reasoning"]
	if !ok {
		return "", false
	}
	var r map[string]json.RawMessage
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatalf("decode reasoning: %v (%s)", err, raw)
	}
	if len(r) != 1 {
		t.Fatalf("reasoning = %s, want only effort", raw)
	}
	var effort string
	if err := json.Unmarshal(r["effort"], &effort); err != nil {
		t.Fatalf("decode reasoning.effort: %v (%s)", err, raw)
	}
	return effort, true
}

func TestWireCheckAndCards(t *testing.T) {
	p := protocol(t)
	if p.Wire() != llm.WireResponses {
		t.Errorf("Wire() = %q, want %q", p.Wire(), llm.WireResponses)
	}
	if p.ReplayBoundToHistory() {
		t.Error("ReplayBoundToHistory() = true, want false")
	}
	for _, thinking := range []string{"", "off", "adaptive"} {
		if err := p.Check(model(p, "gpt-6.3-astra", "high", thinking)); err != nil {
			t.Errorf("Check thinking %q = %v, want nil", thinking, err)
		}
	}
	for _, thinking := range []string{"enabled", "none", "summarized", "bogus"} {
		if err := p.Check(model(p, "gpt-6.3-astra", "high", thinking)); err == nil {
			t.Errorf("Check thinking %q = nil, want error", thinking)
		}
	}
	for _, id := range []string{"chat-latest", "gpt-5.3-chat-latest"} {
		c, ok := llm.CardOf(id)
		if !ok || c.Protocol != "openai-chat" {
			t.Errorf("%s protocol = %q, want openai-chat", id, c.Protocol)
		}
	}
	for _, id := range []string{"gpt-6.3-astra", "gpt-5.6-sol", "gpt-5.5", "gpt-5.5-pro", "gpt-5.3-codex"} {
		c, ok := llm.CardOf(id)
		if !ok || c.Protocol != "openai" {
			t.Errorf("%s protocol = %q, want openai", id, c.Protocol)
		}
	}
	for _, c := range llm.Cards() {
		p, ok := llm.Named(c.Protocol)
		if !ok {
			t.Errorf("%s: protocol %q is not registered", c.ID, c.Protocol)
			continue
		}
		if err := p.Check(model(p, c.ID, c.Effort, c.Thinking)); err != nil {
			t.Errorf("%s: Check = %v, want nil", c.ID, err)
		}
	}
}

// Representative models of every kind in the pack: the newest family
// without minimal or none, GPT-6.1 Terra with none, GPT-6 Luna whose
// card lists none that GPT-6 removed, GPT-5.6, GPT-5.5 with xhigh as top,
// the pro models starting at medium, GPT-5.3 Codex without none, and the
// chat-latest ids with no effort setting at all. A dated snapshot takes
// its base model's levels by longest prefix, a future model and any
// unrelated name take the newest model's levels, and a dated pro snapshot
// takes the pro levels rather than the shorter base model's.
var effortExpectations = map[string]struct {
	effort map[string]string
	off    string
}{
	"gpt-6.3-astra": {
		effort: map[string]string{"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"},
		off:    "low",
	},
	"gpt-6.1-terra": {
		effort: map[string]string{"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"},
		off:    "none",
	},
	"gpt-6-luna": {
		effort: map[string]string{"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"},
		off:    "low",
	},
	"gpt-5.6-sol": {
		effort: map[string]string{"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"},
		off:    "none",
	},
	"gpt-5.5": {
		effort: map[string]string{"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "xhigh"},
		off:    "none",
	},
	"gpt-5.5-pro": {
		effort: map[string]string{"": "", "minimal": "medium", "low": "medium", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "xhigh"},
		off:    "medium",
	},
	"gpt-5.4-pro": {
		effort: map[string]string{"": "", "minimal": "medium", "low": "medium", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "xhigh"},
		off:    "medium",
	},
	"gpt-5.3-codex": {
		effort: map[string]string{"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "xhigh"},
		off:    "low",
	},
	"chat-latest": {
		effort: map[string]string{"": "", "minimal": "", "low": "", "medium": "", "high": "", "xhigh": "", "max": ""},
		off:    "",
	},
	"gpt-5.3-chat-latest": {
		effort: map[string]string{"": "", "minimal": "", "low": "", "medium": "", "high": "", "xhigh": "", "max": ""},
		off:    "",
	},
	"gpt-6.3-astra-2026-12-01": {
		effort: map[string]string{"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"},
		off:    "low",
	},
	"gpt-6.4-astra": {
		effort: map[string]string{"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"},
		off:    "low",
	},
	"totally-unrelated-model": {
		effort: map[string]string{"": "", "minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"},
		off:    "low",
	},
	"gpt-5.5-pro-2026-12-01": {
		effort: map[string]string{"": "", "minimal": "medium", "low": "medium", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "xhigh"},
		off:    "medium",
	},
}

func TestEffortMapping(t *testing.T) {
	p := protocol(t)
	efforts := append([]string{""}, llm.Efforts...)
	for name, want := range effortExpectations {
		for _, thinking := range []string{"", "adaptive"} {
			for _, effort := range efforts {
				b, raw := body(t, model(p, name, effort, thinking), userRequest(p))
				got, ok := reasoningEffort(t, b)
				wantEffort := want.effort[effort]
				if wantEffort == "" {
					if ok {
						t.Errorf("%s effort %q thinking %q: reasoning = %s, want absent (%s)", name, effort, thinking, b["reasoning"], raw)
					}
				} else if !ok || got != wantEffort {
					t.Errorf("%s effort %q thinking %q: effort = %q present %v, want %q (%s)", name, effort, thinking, got, ok, wantEffort, raw)
				}
				var gotModel string
				if err := json.Unmarshal(b["model"], &gotModel); err != nil || gotModel != name {
					t.Errorf("model = %q (%v), want %q", gotModel, err, name)
				}
			}
		}
		for _, effort := range efforts {
			b, raw := body(t, model(p, name, effort, "off"), userRequest(p))
			got, ok := reasoningEffort(t, b)
			if want.off == "" {
				if ok {
					t.Errorf("%s effort %q thinking off: reasoning = %s, want absent (%s)", name, effort, b["reasoning"], raw)
				}
			} else if !ok || got != want.off {
				t.Errorf("%s effort %q thinking off: effort = %q present %v, want %q (%s)", name, effort, got, ok, want.off, raw)
			}
		}
	}
}

func TestRequestShapeToolsNoToolsMaxTokens(t *testing.T) {
	p := protocol(t)
	m := model(p, "gpt-6.3-astra", "high", "adaptive")
	tools := p.EncodeTools([]llm.Tool{{
		Name:        "get_weather",
		Description: "Weather for a city",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`),
	}})

	r := userRequest(p)
	r.Tools = tools
	b, raw := body(t, m, r)
	if _, ok := b["tools"]; !ok {
		t.Fatalf("tools absent: %s", raw)
	}
	if _, ok := b["tool_choice"]; ok {
		t.Errorf("tool_choice present without NoTools: %s", b["tool_choice"])
	}
	if string(b["store"]) != "false" {
		t.Errorf("store = %s, want false", b["store"])
	}
	if string(b["include"]) != `["reasoning.encrypted_content"]` {
		t.Errorf("include = %s, want reasoning.encrypted_content", b["include"])
	}
	if string(b["stream"]) != "true" {
		t.Errorf("stream = %s, want true", b["stream"])
	}

	r.NoTools = true
	b, _ = body(t, m, r)
	if _, ok := b["tools"]; !ok {
		t.Error("tools dropped under NoTools, want them kept")
	}
	if string(b["tool_choice"]) != `"none"` {
		t.Errorf("tool_choice = %s, want none", b["tool_choice"])
	}

	capped := userRequest(p)
	capped.MaxOutputTokens = 512
	b, _ = body(t, m, capped)
	if string(b["max_output_tokens"]) != "512" {
		t.Errorf("max_output_tokens = %s, want 512", b["max_output_tokens"])
	}
	b, _ = body(t, m, userRequest(p))
	if string(b["max_output_tokens"]) != "128000" {
		t.Errorf("max_output_tokens = %s, want model cap 128000", b["max_output_tokens"])
	}

	first := bytes.Join(p.Build(m, userRequest(p)).Body, nil)
	second := bytes.Join(p.Build(m, userRequest(p)).Body, nil)
	if !bytes.Equal(first, second) {
		t.Errorf("body not stable:\n%s\n%s", first, second)
	}
}

func TestEncodeAndBuildImages(t *testing.T) {
	p := protocol(t)
	m := model(p, "gpt-6.3-astra", "", "adaptive")
	m.Images = true
	r := llm.Request{Messages: []llm.Encoded{p.Encode(llm.Message{
		Role: "user", Content: "look",
		Images: []llm.Image{{Type: "image/png", Data: []byte("png")}},
	})}}
	_, raw := body(t, m, r)
	for _, want := range []string{`"type":"input_image"`, `"image_url":"data:image/png;base64,cG5n"`, `"type":"input_text"`} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Errorf("body lacks %s: %s", want, raw)
		}
	}
}

// A recorded-style Responses stream with reasoning, visible text and a
// tool call: only visible text reaches onText, and the reasoning item with
// its encrypted content goes back with the assistant turn.
func TestParseThinkingToolCallRoundTrip(t *testing.T) {
	p := protocol(t)
	sse := `event: response.created
data: {"type":"response.created","response":{"id":"resp_1","object":"response","status":"in_progress","model":"gpt-6.3-astra","output":[]}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[]}}

event: response.reasoning_summary_text.delta
data: {"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":0,"delta":"Thinking about the weather."}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"Thinking about the weather."}],"encrypted_content":"enc-xyz"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":1,"item":{"id":"msg_1","type":"message","status":"in_progress","role":"assistant","content":[]}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"content_index":0,"delta":"Checking "}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"content_index":0,"delta":"now."}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":1,"item":{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Checking now.","annotations":[]}]}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":2,"item":{"id":"fc_1","type":"function_call","status":"in_progress","arguments":"","call_id":"call_9","name":"get_weather"}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":2,"delta":"{\"city\":\"Paris\"}"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":2,"item":{"id":"fc_1","type":"function_call","status":"completed","arguments":"{\"city\":\"Paris\"}","call_id":"call_9","name":"get_weather"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","output":[],"usage":{"input_tokens":20,"input_tokens_details":{"cached_tokens":3},"output_tokens":42,"output_tokens_details":{"reasoning_tokens":10},"total_tokens":62}}}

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
	if len(reply.ToolCalls) != 1 || reply.ToolCalls[0].ID != "call_9" || reply.ToolCalls[0].Name != "get_weather" || reply.ToolCalls[0].Arguments != `{"city":"Paris"}` {
		t.Errorf("ToolCalls = %+v", reply.ToolCalls)
	}
	if reply.Usage != (llm.Usage{Input: 20, Cached: 3, Output: 42}) {
		t.Errorf("Usage = %+v", reply.Usage)
	}
	if !json.Valid(reply.Replay) || !bytes.Contains(reply.Replay, []byte(`"encrypted_content":"enc-xyz"`)) {
		t.Fatalf("Replay = %s, want reasoning items with encrypted content", reply.Replay)
	}

	enc := p.Encode(llm.Message{Role: "assistant", Content: reply.Content, ToolCalls: reply.ToolCalls, Replay: reply.Replay})
	for _, want := range []string{`"type":"reasoning"`, `"encrypted_content":"enc-xyz"`, `"type":"function_call"`, `"call_id":"call_9"`} {
		if !bytes.Contains(enc.Body, []byte(want)) {
			t.Errorf("encoded assistant body %s lacks %s", enc.Body, want)
		}
	}

	follow := model(p, "gpt-6.3-astra", "high", "adaptive")
	r := llm.Request{
		System: "be brief",
		Messages: []llm.Encoded{
			p.Encode(llm.Message{Role: "user", Content: "What is the weather?"}),
			enc,
			p.Encode(llm.Message{Role: "tool", ToolCallID: "call_9", Content: "sunny"}),
		},
	}
	b, raw := body(t, follow, r)
	if string(b["instructions"]) != `"be brief"` {
		t.Errorf("instructions = %s, want be brief", b["instructions"])
	}
	var input []struct {
		Type             string `json:"type"`
		Role             string `json:"role"`
		CallID           string `json:"call_id"`
		EncryptedContent string `json:"encrypted_content"`
	}
	if err := json.Unmarshal(b["input"], &input); err != nil {
		t.Fatalf("decode input: %v (%s)", err, raw)
	}
	types := make([]string, len(input))
	for i, item := range input {
		types[i] = item.Type
	}
	if got := strings.Join(types, ","); got != "message,reasoning,message,function_call,function_call_output" {
		t.Errorf("input item types = %s, want message,reasoning,message,function_call,function_call_output (%s)", got, raw)
	}
	if input[1].EncryptedContent != "enc-xyz" {
		t.Errorf("replayed reasoning encrypted_content = %q, want enc-xyz", input[1].EncryptedContent)
	}
	if input[3].CallID != "call_9" || input[4].CallID != "call_9" {
		t.Errorf("call ids = %q, %q, want call_9", input[3].CallID, input[4].CallID)
	}
}
