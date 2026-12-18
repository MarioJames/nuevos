package responses_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/llm/responses"
)

var proto = responses.Responses{}

func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, "data: %s\n\n", e)
	}
	return b.String()
}

func parse(t *testing.T, stream string) (llm.Reply, string, error) {
	t.Helper()
	var streamed strings.Builder
	reply, err := proto.Parse(llm.NewEvents(strings.NewReader(stream)), func(s string) {
		streamed.WriteString(s)
	})
	return reply, streamed.String(), err
}

func TestParseParallelToolCalls(t *testing.T) {
	const first = `{"type":"function_call","id":"fc_1","call_id":"call_a","name":"weather","arguments":"{\"city\":\"Paris\"}"}`
	const second = `{"type":"function_call","id":"fc_2","call_id":"call_b","name":"time","arguments":""}`
	const message = `{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Done","annotations":[]}]}`

	reply, streamed, err := parse(t, sse(
		`{"type":"response.output_text.delta","delta":"Hel"}`,
		`{"type":"response.output_item.done","item":`+message+`}`,
		`{"type":"response.output_item.done","item":`+first+`}`,
		`{"type":"response.output_item.done","item":`+second+`}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":20},"output_tokens":30}}}`,
	))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if streamed != "Hel" {
		t.Fatalf("streamed = %q, want Hel", streamed)
	}
	if reply.Content != "Done" {
		t.Fatalf("content = %q, want Done", reply.Content)
	}
	if len(reply.ToolCalls) != 2 {
		t.Fatalf("tool calls = %+v, want 2", reply.ToolCalls)
	}
	if reply.ToolCalls[0] != (llm.ToolCall{ID: "call_a", Name: "weather", Arguments: `{"city":"Paris"}`}) {
		t.Fatalf("first call = %+v", reply.ToolCalls[0])
	}
	if reply.ToolCalls[1] != (llm.ToolCall{ID: "call_b", Name: "time", Arguments: "{}"}) {
		t.Fatalf("second call = %+v", reply.ToolCalls[1])
	}
	if reply.FinishReason != "tool_calls" {
		t.Fatalf("finish reason = %q, want tool_calls", reply.FinishReason)
	}
	if reply.Usage != (llm.Usage{Input: 100, Cached: 20, Output: 30}) {
		t.Fatalf("usage = %+v", reply.Usage)
	}
	if len(reply.Replay) != 0 {
		t.Fatalf("replay = %s, want empty without reasoning", reply.Replay)
	}
}

func TestReasoningReplayRoundTrip(t *testing.T) {
	const reasoning = `{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"ENC"}`
	const call = `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":"{}"}`

	reply, _, err := parse(t, sse(
		`{"type":"response.output_item.done","item":`+reasoning+`}`,
		`{"type":"response.output_item.done","item":`+call+`}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":2}}}`,
	))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	wantReplay := `[` + reasoning + `,` + call + `]`
	if string(reply.Replay) != wantReplay {
		t.Fatalf("replay = %s, want %s", reply.Replay, wantReplay)
	}
	if len(reply.ToolCalls) != 1 || reply.ToolCalls[0].ID != "call_1" || reply.ToolCalls[0].Arguments != "{}" {
		t.Fatalf("tool calls = %+v", reply.ToolCalls)
	}

	encoded := proto.Encode(llm.Message{Role: "assistant", Replay: reply.Replay})
	if string(encoded.Body) != reasoning+","+call {
		t.Fatalf("encoded body = %s", encoded.Body)
	}

	out := proto.Build(llm.Model{Name: "m", APIKey: "k"}, llm.Request{Messages: []llm.Encoded{encoded}})
	var body struct {
		Store bool              `json:"store"`
		Input []json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(join(out.Body), &body); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if body.Store {
		t.Fatal("store = true, want false")
	}
	if len(body.Input) != 2 {
		t.Fatalf("input items = %d, want 2", len(body.Input))
	}
	if string(body.Input[0]) != reasoning || string(body.Input[1]) != call {
		t.Fatalf("input = %s, %s", body.Input[0], body.Input[1])
	}
}

func TestParseIncomplete(t *testing.T) {
	reply, _, err := parse(t, sse(
		`{"type":"response.output_item.done","item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"partial"}]}}`,
		`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":5,"input_tokens_details":{"cached_tokens":1},"output_tokens":3}}}`,
	))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if reply.FinishReason != "length" {
		t.Fatalf("finish reason = %q, want length", reply.FinishReason)
	}
	if reply.Content != "partial" {
		t.Fatalf("content = %q", reply.Content)
	}
	if reply.Usage != (llm.Usage{Input: 5, Cached: 1, Output: 3}) {
		t.Fatalf("usage = %+v", reply.Usage)
	}

	reply, _, err = parse(t, sse(
		`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"content_filter"}}}`,
	))
	if err != nil {
		t.Fatalf("Parse content_filter: %v", err)
	}
	if reply.FinishReason != "content_filter" {
		t.Fatalf("finish reason = %q, want content_filter", reply.FinishReason)
	}
}

func TestParseFailedAndErrorEvents(t *testing.T) {
	_, _, err := parse(t, sse(
		`{"type":"response.failed","response":{"error":{"code":"server_error","message":"boom"}}}`,
	))
	var streamErr *llm.StreamError
	if !errors.As(err, &streamErr) {
		t.Fatalf("err = %v, want *llm.StreamError", err)
	}
	if streamErr.Body != `{"code":"server_error","message":"boom"}` {
		t.Fatalf("body = %q", streamErr.Body)
	}

	const errorEvent = `{"type":"error","code":"rate_limit_exceeded","message":"slow down"}`
	_, _, err = parse(t, sse(errorEvent))
	streamErr = nil
	if !errors.As(err, &streamErr) {
		t.Fatalf("err = %v, want *llm.StreamError", err)
	}
	if streamErr.Body != errorEvent {
		t.Fatalf("body = %q, want %q", streamErr.Body, errorEvent)
	}
}

func TestParseTruncatedStream(t *testing.T) {
	_, _, err := parse(t, sse(
		`{"type":"response.output_text.delta","delta":"Hi"}`,
	))
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestParseRefusalCountsAsText(t *testing.T) {
	reply, _, err := parse(t, sse(
		`{"type":"response.output_item.done","item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"A"},{"type":"refusal","refusal":"B"}]}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":1}}}`,
	))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if reply.Content != "AB" {
		t.Fatalf("content = %q, want AB", reply.Content)
	}
	if reply.FinishReason != "stop" {
		t.Fatalf("finish reason = %q, want stop", reply.FinishReason)
	}
}

func TestBuildHistoryOrder(t *testing.T) {
	messages := []llm.Encoded{
		proto.Encode(llm.Message{Role: "user", Content: "hi"}),
		proto.Encode(llm.Message{Role: "assistant", Content: "thinking", ToolCalls: []llm.ToolCall{
			{ID: "call_1", Name: "get", Arguments: `{"x":1}`},
		}}),
		proto.Encode(llm.Message{Role: "tool", ToolCallID: "call_1", Content: `{"ok":true}`}),
	}
	out := proto.Build(llm.Model{Name: "gpt", APIKey: "secret"}, llm.Request{System: "be nice", Messages: messages})
	if out.Path != "/responses" {
		t.Fatalf("path = %q", out.Path)
	}
	if out.Header["Authorization"] != "Bearer secret" {
		t.Fatalf("authorization = %q", out.Header["Authorization"])
	}
	var body struct {
		Model        string   `json:"model"`
		Stream       bool     `json:"stream"`
		Store        bool     `json:"store"`
		Include      []string `json:"include"`
		Instructions string   `json:"instructions"`
		Input        []struct {
			Type      string `json:"type"`
			Role      string `json:"role"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Output    string `json:"output"`
			Content   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"input"`
	}
	if err := json.Unmarshal(join(out.Body), &body); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if body.Model != "gpt" || !body.Stream || body.Store || body.Instructions != "be nice" {
		t.Fatalf("unexpected body header fields: %+v", body)
	}
	if len(body.Include) != 1 || body.Include[0] != "reasoning.encrypted_content" {
		t.Fatalf("include = %v", body.Include)
	}
	if len(body.Input) != 4 {
		t.Fatalf("input items = %d, want 4: %s", len(body.Input), join(out.Body))
	}
	if body.Input[0].Type != "message" || body.Input[0].Role != "user" ||
		len(body.Input[0].Content) != 1 || body.Input[0].Content[0].Type != "input_text" || body.Input[0].Content[0].Text != "hi" {
		t.Fatalf("item 0 = %+v", body.Input[0])
	}
	if body.Input[1].Type != "message" || body.Input[1].Role != "assistant" ||
		len(body.Input[1].Content) != 1 || body.Input[1].Content[0].Type != "output_text" || body.Input[1].Content[0].Text != "thinking" {
		t.Fatalf("item 1 = %+v", body.Input[1])
	}
	if body.Input[2].Type != "function_call" || body.Input[2].CallID != "call_1" || body.Input[2].Name != "get" || body.Input[2].Arguments != `{"x":1}` {
		t.Fatalf("item 2 = %+v", body.Input[2])
	}
	if body.Input[3].Type != "function_call_output" || body.Input[3].CallID != "call_1" || body.Input[3].Output != `{"ok":true}` {
		t.Fatalf("item 3 = %+v", body.Input[3])
	}
}

func TestEncodeToolsAndBuildOptions(t *testing.T) {
	if tools := proto.EncodeTools(nil); tools != nil {
		t.Fatalf("EncodeTools(nil) = %s, want nil", tools)
	}
	encodedTools := proto.EncodeTools([]llm.Tool{
		{Name: "first", Description: "does things"},
		{Name: "second", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
	})
	var tools []map[string]json.RawMessage
	if err := json.Unmarshal(encodedTools, &tools); err != nil {
		t.Fatalf("decode tools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("tools = %d, want 2", len(tools))
	}
	if string(tools[0]["type"]) != `"function"` || string(tools[0]["name"]) != `"first"` ||
		string(tools[0]["description"]) != `"does things"` || string(tools[0]["parameters"]) != `{"type":"object"}` ||
		string(tools[0]["strict"]) != "false" {
		t.Fatalf("tool 0 = %v", tools[0])
	}
	if string(tools[1]["parameters"]) != `{"type":"object","properties":{}}` {
		t.Fatalf("tool 1 parameters = %s", tools[1]["parameters"])
	}

	out := proto.Build(llm.Model{Name: "gpt", APIKey: "k", MaxOutputTokens: 77}, llm.Request{
		Messages: []llm.Encoded{proto.Encode(llm.Message{Role: "user", Content: "hi"})},
		Tools:    encodedTools,
		NoTools:  true,
	})
	var body map[string]json.RawMessage
	if err := json.Unmarshal(join(out.Body), &body); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if string(body["tool_choice"]) != `"none"` {
		t.Fatalf("tool_choice = %s", body["tool_choice"])
	}
	if string(body["max_output_tokens"]) != "77" {
		t.Fatalf("max_output_tokens = %s", body["max_output_tokens"])
	}
	if _, ok := body["instructions"]; ok {
		t.Fatal("empty system should omit instructions")
	}

	minimal := proto.Build(llm.Model{Name: "gpt", APIKey: "k"}, llm.Request{
		Messages: []llm.Encoded{proto.Encode(llm.Message{Role: "user", Content: "hi"})},
		NoTools:  true,
	})
	body = nil
	if err := json.Unmarshal(join(minimal.Body), &body); err != nil {
		t.Fatalf("decode minimal request: %v", err)
	}
	for _, key := range []string{"instructions", "tools", "tool_choice", "max_output_tokens"} {
		if _, ok := body[key]; ok {
			t.Fatalf("unexpected %q in minimal request", key)
		}
	}
}

func TestEncodeEmptyAssistant(t *testing.T) {
	encoded := proto.Encode(llm.Message{Role: "assistant"})
	var item struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(encoded.Body, &item); err != nil {
		t.Fatalf("decode %s: %v", encoded.Body, err)
	}
	if item.Type != "message" || item.Role != "assistant" || len(item.Content) != 1 ||
		item.Content[0].Type != "output_text" || item.Content[0].Text != "(no content)" {
		t.Fatalf("item = %+v", item)
	}
}

func TestBuildEffort(t *testing.T) {
	history := []llm.Encoded{proto.Encode(llm.Message{Role: "user", Content: "hi"})}
	tests := []struct {
		name       string
		effort     string
		wantEffort string
	}{
		{name: "empty"},
		{name: "low", effort: "low", wantEffort: "low"},
		{name: "high", effort: "high", wantEffort: "high"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := proto.Build(llm.Model{Name: "gpt", Effort: tc.effort}, llm.Request{Messages: history})
			raw := join(out.Body)
			var body map[string]json.RawMessage
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatalf("decode body %s: %v", raw, err)
			}
			reasoningRaw, hasReasoning := body["reasoning"]
			if tc.wantEffort == "" {
				if hasReasoning {
					t.Errorf("reasoning = %s, want absent", reasoningRaw)
				}
				return
			}
			if !hasReasoning {
				t.Fatalf("reasoning absent, want effort %q: %s", tc.wantEffort, raw)
			}
			var reasoning struct {
				Effort string `json:"effort"`
			}
			if err := json.Unmarshal(reasoningRaw, &reasoning); err != nil {
				t.Fatalf("decode reasoning %s: %v", reasoningRaw, err)
			}
			if reasoning.Effort != tc.wantEffort {
				t.Errorf("effort = %q, want %q", reasoning.Effort, tc.wantEffort)
			}
		})
	}
}

func join(parts [][]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}
