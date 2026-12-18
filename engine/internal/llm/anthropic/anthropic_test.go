package anthropic_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
)

func runParse(sse string) (llm.Reply, string, error) {
	var streamed strings.Builder
	reply, err := anthropic.Messages{}.Parse(llm.NewEvents(strings.NewReader(sse)), func(s string) {
		streamed.WriteString(s)
	})
	return reply, streamed.String(), err
}

func parseOK(t *testing.T, sse string) (llm.Reply, string) {
	t.Helper()
	reply, streamed, err := runParse(sse)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return reply, streamed
}

type builtMessage struct {
	Role    string           `json:"role"`
	Content []map[string]any `json:"content"`
}

type builtRequest struct {
	Model      string           `json:"model"`
	MaxTokens  int64            `json:"max_tokens"`
	Stream     bool             `json:"stream"`
	System     []map[string]any `json:"system"`
	Messages   []builtMessage   `json:"messages"`
	Tools      []map[string]any `json:"tools"`
	ToolChoice map[string]any   `json:"tool_choice"`
}

func decodeBuilt(t *testing.T, req llm.HTTPRequest) builtRequest {
	t.Helper()
	var body builtRequest
	if err := json.Unmarshal(bytes.Join(req.Body, nil), &body); err != nil {
		t.Fatalf("decode built body %q: %v", bytes.Join(req.Body, nil), err)
	}
	return body
}

func decodeBlocks(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	wrapped := append(append([]byte{'['}, body...), ']')
	var blocks []map[string]any
	if err := json.Unmarshal(wrapped, &blocks); err != nil {
		t.Fatalf("decode blocks %q: %v", body, err)
	}
	return blocks
}

func TestParseSplitToolJSONTwoCalls(t *testing.T) {
	sse := `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude-test","stop_reason":null,"usage":{"input_tokens":10,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Checking "}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"both places."}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"San Fran"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"cisco\",\"units\":\"celsius\"}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: content_block_start
data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_2","name":"get_time","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"tz\":"}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"UTC\"}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":2}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":42}}

event: message_stop
data: {"type":"message_stop"}

`
	reply, streamed := parseOK(t, sse)
	if streamed != "Checking both places." {
		t.Errorf("streamed text = %q, want %q", streamed, "Checking both places.")
	}
	if reply.Content != "Checking both places." {
		t.Errorf("Content = %q, want joined text", reply.Content)
	}
	wantCalls := []llm.ToolCall{
		{ID: "toolu_1", Name: "get_weather", Arguments: `{"city":"San Francisco","units":"celsius"}`},
		{ID: "toolu_2", Name: "get_time", Arguments: `{"tz":"UTC"}`},
	}
	if !reflect.DeepEqual(reply.ToolCalls, wantCalls) {
		t.Errorf("ToolCalls = %+v, want %+v", reply.ToolCalls, wantCalls)
	}
	if reply.FinishReason != "tool_calls" {
		t.Errorf("FinishReason = %q, want tool_calls", reply.FinishReason)
	}
	if reply.Usage != (llm.Usage{Input: 15, Cached: 3, Output: 42}) {
		t.Errorf("Usage = %+v, want {15 3 42}", reply.Usage)
	}
	if reply.Replay != nil {
		t.Errorf("Replay = %s, want nil without thinking blocks", reply.Replay)
	}
}

func TestThinkingRoundTripPreservesSignature(t *testing.T) {
	sse := `event: message_start
data: {"type":"message_start","message":{"id":"msg_2","type":"message","role":"assistant","content":[],"model":"claude-test","stop_reason":null,"usage":{"input_tokens":20,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Need the "}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"weather."}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"abc123"}}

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

event: content_block_start
data: {"type":"content_block_start","index":3,"content_block":{"type":"web_search_tool_result","tool_use_id":"srv_1","content":[{"type":"web_search_result","url":"https://example.com","title":"Example"}]}}

event: content_block_stop
data: {"type":"content_block_stop","index":3}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":20}}

event: message_stop
data: {"type":"message_stop"}

`
	reply, streamed := parseOK(t, sse)
	if streamed != "Checking now." {
		t.Errorf("streamed = %q, thinking must not be streamed", streamed)
	}
	if reply.Replay == nil {
		t.Fatal("Replay is nil, want thinking blocks preserved")
	}

	protocol := anthropic.Messages{}
	assistant := protocol.Encode(llm.Message{
		Role: "assistant", Content: reply.Content,
		ToolCalls: reply.ToolCalls, Replay: reply.Replay,
	})
	if assistant.Role != "assistant" {
		t.Fatalf("assistant Encoded.Role = %q, want assistant", assistant.Role)
	}
	history := []llm.Encoded{
		protocol.Encode(llm.Message{Role: "user", Content: "weather in Paris?"}),
		assistant,
		protocol.Encode(llm.Message{Role: "user", Content: "thanks"}),
	}
	body := decodeBuilt(t, protocol.Build(
		llm.Model{Name: "claude-test"}, llm.Request{Messages: history}))
	if len(body.Messages) != 3 {
		t.Fatalf("built messages = %+v, want 3", body.Messages)
	}
	got := body.Messages[1].Content
	if len(got) != 4 {
		t.Fatalf("assistant blocks = %+v, want 4 including the unknown block", got)
	}
	want := []map[string]any{
		{"type": "thinking", "thinking": "Need the weather.", "signature": "sig-abc123"},
		{"type": "text", "text": "Checking now."},
		{"type": "tool_use", "id": "toolu_9", "name": "get_weather", "input": map[string]any{"city": "Paris"}},
	}
	if !reflect.DeepEqual(got[:3], want) {
		t.Errorf("round-trip blocks = %+v, want %+v", got[:3], want)
	}
	if got[3]["type"] != "web_search_tool_result" || got[3]["tool_use_id"] != "srv_1" {
		t.Errorf("unknown block = %+v, want preserved web_search_tool_result", got[3])
	}
}

func TestTwoToolResultsJoinOneUserMessage(t *testing.T) {
	protocol := anthropic.Messages{}
	history := []llm.Encoded{
		protocol.Encode(llm.Message{Role: "user", Content: "weather?"}),
		protocol.Encode(llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "toolu_1", Name: "get_weather", Arguments: `{"city":"A"}`},
			{ID: "toolu_2", Name: "get_weather", Arguments: `{"city":"B"}`},
		}}),
		protocol.Encode(llm.Message{Role: "tool", ToolCallID: "toolu_1", Content: "sunny in A"}),
		protocol.Encode(llm.Message{Role: "tool", ToolCallID: "toolu_2", Content: "rain in B"}),
	}
	body := decodeBuilt(t, protocol.Build(
		llm.Model{Name: "claude-test"}, llm.Request{Messages: history}))
	if len(body.Messages) != 3 {
		t.Fatalf("messages = %+v, want 3 with tool results joined", body.Messages)
	}
	last := body.Messages[2]
	if last.Role != "user" || len(last.Content) != 2 {
		t.Fatalf("last message = %+v, want one user message with two blocks", last)
	}
	if last.Content[0]["type"] != "tool_result" || last.Content[0]["tool_use_id"] != "toolu_1" || last.Content[0]["content"] != "sunny in A" {
		t.Errorf("first tool_result = %+v", last.Content[0])
	}
	if last.Content[1]["type"] != "tool_result" || last.Content[1]["tool_use_id"] != "toolu_2" || last.Content[1]["content"] != "rain in B" {
		t.Errorf("second tool_result = %+v", last.Content[1])
	}
}

func TestTruncatedStream(t *testing.T) {
	sse := `event: message_start
data: {"type":"message_start","message":{"id":"msg_3","type":"message","role":"assistant","content":[],"usage":{"input_tokens":5,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}

`
	_, _, err := runParse(sse)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("err = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestOverloadedStreamError(t *testing.T) {
	sse := `event: message_start
data: {"type":"message_start","message":{"id":"msg_4","type":"message","role":"assistant","content":[],"usage":{"input_tokens":5,"output_tokens":1}}}

event: error
data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}

`
	_, _, err := runParse(sse)
	var streamErr *llm.StreamError
	if !errors.As(err, &streamErr) {
		t.Fatalf("err = %T %v, want *llm.StreamError", err, err)
	}
	if !strings.Contains(streamErr.Body, "overloaded_error") {
		t.Errorf("StreamError.Body = %q, want overloaded_error", streamErr.Body)
	}
}

func TestCacheControlLeavesEncodedUnchanged(t *testing.T) {
	protocol := anthropic.Messages{}
	history := []llm.Encoded{
		protocol.Encode(llm.Message{Role: "user", Content: "first"}),
		protocol.Encode(llm.Message{Role: "assistant", Content: "working"}),
		protocol.Encode(llm.Message{Role: "user", Content: "last question"}),
	}
	saved := make([][]byte, len(history))
	for i, m := range history {
		saved[i] = append([]byte(nil), m.Body...)
	}
	req := protocol.Build(
		llm.Model{Name: "claude-test", APIKey: "secret"},
		llm.Request{System: "Be brief.", Messages: history})
	if req.Path != "/v1/messages" {
		t.Errorf("Path = %q, want /v1/messages", req.Path)
	}
	if req.Header["x-api-key"] != "secret" || req.Header["anthropic-version"] != "2023-06-01" {
		t.Errorf("Header = %v, want x-api-key and anthropic-version", req.Header)
	}
	for i, m := range history {
		if !bytes.Equal(m.Body, saved[i]) {
			t.Errorf("encoded message %d mutated by Build: %q -> %q", i, saved[i], m.Body)
		}
	}
	body := decodeBuilt(t, req)
	if body.Model != "claude-test" || body.MaxTokens != 8192 || !body.Stream {
		t.Errorf("built header fields = %+v, want claude-test/8192/stream", body)
	}
	if len(body.System) != 1 || body.System[0]["text"] != "Be brief." {
		t.Fatalf("system = %+v, want one text block", body.System)
	}
	if cc, ok := body.System[0]["cache_control"].(map[string]any); !ok || cc["type"] != "ephemeral" {
		t.Errorf("system cache_control = %+v, want ephemeral", body.System[0]["cache_control"])
	}
	lastContent := body.Messages[len(body.Messages)-1].Content
	lastBlock := lastContent[len(lastContent)-1]
	if cc, ok := lastBlock["cache_control"].(map[string]any); !ok || cc["type"] != "ephemeral" {
		t.Errorf("last block cache_control = %+v, want ephemeral on %+v", lastBlock["cache_control"], lastBlock)
	}
	earlier := body.Messages[1].Content[0]
	if _, ok := earlier["cache_control"]; ok {
		t.Errorf("earlier block gained cache_control: %+v", earlier)
	}
}

func TestNoCacheControlOnThinkingLastBlock(t *testing.T) {
	protocol := anthropic.Messages{}
	history := []llm.Encoded{{Role: "assistant", Body: []byte(`{"type":"thinking","thinking":"t","signature":"s"}`)}}
	body := decodeBuilt(t, protocol.Build(
		llm.Model{Name: "claude-test"}, llm.Request{Messages: history}))
	block := body.Messages[0].Content[0]
	if _, ok := block["cache_control"]; ok {
		t.Errorf("thinking block gained cache_control: %+v", block)
	}
}

func TestEncodeFallbacks(t *testing.T) {
	protocol := anthropic.Messages{}

	blocks := decodeBlocks(t, protocol.Encode(llm.Message{Role: "assistant"}).Body)
	if len(blocks) != 1 || blocks[0]["type"] != "text" || blocks[0]["text"] != "(no content)" {
		t.Errorf("empty assistant = %+v, want (no content) text block", blocks)
	}

	blocks = decodeBlocks(t, protocol.Encode(llm.Message{
		Role: "assistant",
		ToolCalls: []llm.ToolCall{
			{ID: "toolu_1", Name: "broken", Arguments: "not json"},
			{ID: "toolu_2", Name: "array", Arguments: "[1,2]"},
		},
	}).Body)
	if len(blocks) != 2 {
		t.Fatalf("tool blocks = %+v, want 2 tool_use blocks", blocks)
	}
	for _, b := range blocks {
		if input, ok := b["input"].(map[string]any); !ok || len(input) != 0 {
			t.Errorf("tool input = %+v, want {} for invalid arguments", b["input"])
		}
	}

	blocks = decodeBlocks(t, protocol.Encode(llm.Message{
		Role: "tool", ToolCallID: "toolu_1",
	}).Body)
	if len(blocks) != 1 || blocks[0]["type"] != "tool_result" {
		t.Fatalf("tool_result = %+v, want one block", blocks)
	}
	if _, ok := blocks[0]["content"]; ok {
		t.Errorf("empty tool_result content = %+v, want field omitted", blocks[0])
	}
}

func TestEncodeToolsDefaultsAndNoTools(t *testing.T) {
	protocol := anthropic.Messages{}
	tools := protocol.EncodeTools([]llm.Tool{
		{Name: "search", Description: "Search."},
		{Name: "weather", Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`)},
	})
	var decoded []map[string]any
	if err := json.Unmarshal(tools, &decoded); err != nil {
		t.Fatalf("decode tools: %v", err)
	}
	if len(decoded) != 2 {
		t.Fatalf("tools = %+v, want 2", decoded)
	}
	if schema, ok := decoded[0]["input_schema"].(map[string]any); !ok || schema["type"] != "object" {
		t.Errorf("default input_schema = %+v, want object schema", decoded[0]["input_schema"])
	}
	if schema, ok := decoded[1]["input_schema"].(map[string]any); !ok || schema["type"] != "object" {
		t.Errorf("provided input_schema = %+v", decoded[1]["input_schema"])
	}
	if _, ok := decoded[1]["input_schema"].(map[string]any)["properties"]; !ok {
		t.Errorf("provided input_schema lost properties: %+v", decoded[1])
	}
	if got := protocol.EncodeTools(nil); got != nil {
		t.Errorf("EncodeTools(nil) = %s, want nil", got)
	}

	history := []llm.Encoded{protocol.Encode(llm.Message{Role: "user", Content: "hi"})}
	body := decodeBuilt(t, protocol.Build(
		llm.Model{Name: "claude-test", MaxOutputTokens: 123},
		llm.Request{Messages: history, Tools: tools, NoTools: true}))
	if body.MaxTokens != 123 {
		t.Errorf("max_tokens = %d, want 123", body.MaxTokens)
	}
	if len(body.Tools) != 2 {
		t.Errorf("built tools = %+v, want 2", body.Tools)
	}
	if body.ToolChoice["type"] != "none" {
		t.Errorf("tool_choice = %+v, want none when NoTools", body.ToolChoice)
	}

	body = decodeBuilt(t, protocol.Build(
		llm.Model{Name: "claude-test"},
		llm.Request{Messages: history, NoTools: true}))
	if body.ToolChoice != nil {
		t.Errorf("tool_choice = %+v, want omitted without tools", body.ToolChoice)
	}
}

func TestParseRedactedThinkingReplay(t *testing.T) {
	sse := `event: message_start
data: {"type":"message_start","message":{"id":"msg_5","type":"message","role":"assistant","content":[],"usage":{"input_tokens":5,"cache_read_input_tokens":1,"cache_creation_input_tokens":1,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"encrypted-blob"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Done."}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":7}}

event: message_stop
data: {"type":"message_stop"}

`
	reply, _ := parseOK(t, sse)
	if reply.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop", reply.FinishReason)
	}
	if reply.Usage != (llm.Usage{Input: 7, Cached: 1, Output: 7}) {
		t.Errorf("Usage = %+v, want {7 1 7}", reply.Usage)
	}
	var replayBlocks []map[string]any
	if err := json.Unmarshal(reply.Replay, &replayBlocks); err != nil {
		t.Fatalf("decode Replay: %v", err)
	}
	if len(replayBlocks) != 2 || replayBlocks[0]["type"] != "redacted_thinking" || replayBlocks[0]["data"] != "encrypted-blob" {
		t.Errorf("Replay blocks = %+v, want redacted_thinking preserved", replayBlocks)
	}
}

func TestBuildEffortAndThinking(t *testing.T) {
	protocol := anthropic.Messages{}
	history := []llm.Encoded{protocol.Encode(llm.Message{Role: "user", Content: "hi"})}
	tests := []struct {
		name         string
		effort       string
		thinking     string
		wantThinking string
		wantEffort   string
	}{
		{name: "empty"},
		{name: "adaptive and high", effort: "high", thinking: "adaptive", wantThinking: "adaptive", wantEffort: "high"},
		{name: "off", thinking: "off", wantThinking: "disabled"},
		{name: "low only", effort: "low", wantEffort: "low"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := protocol.Build(
				llm.Model{Name: "claude-test", Effort: tc.effort, Thinking: tc.thinking},
				llm.Request{Messages: history})
			raw := bytes.Join(req.Body, nil)
			if !json.Valid(raw) {
				t.Fatalf("body is not valid JSON: %s", raw)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatalf("decode body %s: %v", raw, err)
			}
			if _, ok := body["budget_tokens"]; ok {
				t.Errorf("budget_tokens must not be sent: %s", raw)
			}
			thinkingRaw, hasThinking := body["thinking"]
			if tc.wantThinking == "" {
				if hasThinking {
					t.Errorf("thinking = %s, want absent", thinkingRaw)
				}
			} else {
				if !hasThinking {
					t.Fatalf("thinking absent, want type %q: %s", tc.wantThinking, raw)
				}
				var thinking struct {
					Type string `json:"type"`
				}
				if err := json.Unmarshal(thinkingRaw, &thinking); err != nil {
					t.Fatalf("decode thinking %s: %v", thinkingRaw, err)
				}
				if thinking.Type != tc.wantThinking {
					t.Errorf("thinking type = %q, want %q", thinking.Type, tc.wantThinking)
				}
			}
			effortRaw, hasEffort := body["output_config"]
			if tc.wantEffort == "" {
				if hasEffort {
					t.Errorf("output_config = %s, want absent", effortRaw)
				}
			} else {
				if !hasEffort {
					t.Fatalf("output_config absent, want effort %q: %s", tc.wantEffort, raw)
				}
				var outputConfig struct {
					Effort string `json:"effort"`
				}
				if err := json.Unmarshal(effortRaw, &outputConfig); err != nil {
					t.Fatalf("decode output_config %s: %v", effortRaw, err)
				}
				if outputConfig.Effort != tc.wantEffort {
					t.Errorf("effort = %q, want %q", outputConfig.Effort, tc.wantEffort)
				}
			}
		})
	}
}
