// Package anthropic speaks the Anthropic Messages format.
package anthropic

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/MarioJames/nuevos/platform/llm"
)

var _ llm.Protocol = Messages{}

// Messages speaks the Anthropic Messages format.
type Messages struct{}

func init() { llm.Register("anthropic", Messages{}) }

func (Messages) Wire() string { return llm.WireAnthropic }

func (Messages) Check(llm.Model) error { return nil }

type cacheControl struct {
	Type string `json:"type"`
}

type textBlock struct {
	Type         string        `json:"type"`
	Text         string        `json:"text"`
	CacheControl *cacheControl `json:"cache_control,omitempty"`
}

type imageBlock struct {
	Type   string      `json:"type"`
	Source imageSource `json:"source"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"` // base64 on the wire
}

type toolUseBlock struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

type toolResultBlock struct {
	Type      string `json:"type"`
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content,omitempty"`
}

// objectJSON returns s when it is a JSON object, and {} otherwise, because
// tool_use.input must be an object on the wire.
func objectJSON(s string) json.RawMessage {
	t := strings.TrimSpace(s)
	if len(t) >= 2 && t[0] == '{' && json.Valid([]byte(t)) {
		return json.RawMessage(t)
	}
	return json.RawMessage(`{}`)
}

func (Messages) Encode(m llm.Message) llm.Encoded {
	switch m.Role {
	case "tool":
		return llm.Encoded{Role: "user", Body: llm.MustJSON(toolResultBlock{
			Type: "tool_result", ToolUseID: m.ToolCallID, Content: m.Content,
		})}
	case "assistant":
		if len(m.Replay) > 2 { // a JSON array; its brackets go
			return llm.Encoded{Role: "assistant", Body: m.Replay[1 : len(m.Replay)-1]}
		}
		var blocks [][]byte
		if m.Content != "" {
			blocks = append(blocks, llm.MustJSON(textBlock{Type: "text", Text: m.Content}))
		}
		for _, c := range m.ToolCalls {
			blocks = append(blocks, llm.MustJSON(toolUseBlock{
				Type: "tool_use", ID: c.ID, Name: c.Name, Input: objectJSON(c.Arguments),
			}))
		}
		if len(blocks) == 0 {
			blocks = append(blocks, llm.MustJSON(textBlock{Type: "text", Text: "(no content)"}))
		}
		return llm.Encoded{Role: "assistant", Body: bytes.Join(blocks, []byte{','})}
	default:
		var blocks [][]byte
		for _, i := range m.Images {
			blocks = append(blocks, llm.MustJSON(imageBlock{"image", imageSource{"base64", i.Type, i.Data}}))
		}
		if m.Content != "" {
			blocks = append(blocks, llm.MustJSON(textBlock{Type: "text", Text: m.Content}))
		}
		if len(blocks) == 0 { // the API rejects empty text blocks and messages without blocks
			blocks = append(blocks, llm.MustJSON(textBlock{Type: "text", Text: "(no content)"}))
		}
		return llm.Encoded{Role: "user", Body: bytes.Join(blocks, []byte{','})}
	}
}

// Anthropic binds every thinking block to the whole conversation before it.
func (Messages) ReplayBoundToHistory() bool { return true }

func (Messages) EncodeTools(tools []llm.Tool) []byte {
	if len(tools) == 0 {
		return nil
	}
	type wireTool struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		InputSchema json.RawMessage `json:"input_schema"`
	}
	out := make([]wireTool, len(tools))
	for i, t := range tools {
		schema := bytes.TrimSpace(t.Parameters)
		if len(schema) == 0 || string(schema) == "null" || !json.Valid(schema) {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		out[i] = wireTool{Name: t.Name, Description: t.Description, InputSchema: schema}
	}
	return llm.MustJSON(out)
}

func (Messages) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	maxTokens := m.MaxOutputTokens
	if r.MaxOutputTokens > 0 {
		maxTokens = r.MaxOutputTokens
	}
	if maxTokens == 0 {
		maxTokens = 8192
	}
	parts := make([][]byte, 0, 2*len(r.Messages)+10)
	parts = append(parts, []byte(`{"model":`), llm.MustJSON(m.Name),
		[]byte(`,"max_tokens":`), []byte(strconv.FormatInt(maxTokens, 10)),
		[]byte(`,"stream":true`))
	if m.Thinking == "adaptive" {
		parts = append(parts, []byte(`,"thinking":{"type":"adaptive"}`))
	} else if m.Thinking == "off" {
		parts = append(parts, []byte(`,"thinking":{"type":"disabled"}`))
	}
	if m.Effort != "" {
		parts = append(parts, []byte(`,"output_config":{"effort":`), llm.MustJSON(m.Effort), []byte{'}'})
	}
	if r.System != "" {
		eph := cacheControl{Type: "ephemeral"}
		parts = append(parts, []byte(`,"system":[`), llm.MustJSON(textBlock{
			Type: "text", Text: r.System, CacheControl: &eph,
		}), []byte{']'})
	}
	parts = append(parts, []byte(`,"messages":[`))
	// Anthropic needs all blocks of one turn in a single message, so
	// neighbours with the same role are joined into one message object.
	for i, m := range r.Messages {
		switch {
		case i == 0 || m.Role != r.Messages[i-1].Role:
			if i > 0 {
				parts = append(parts, []byte(`]},`))
			}
			parts = append(parts, []byte(`{"role":"`+m.Role+`","content":[`))
		default:
			parts = append(parts, []byte{','})
		}
		if i == len(r.Messages)-1 {
			m.Body = addCacheControl(m.Body)
		}
		parts = append(parts, m.Body)
	}
	if len(r.Messages) > 0 {
		parts = append(parts, []byte(`]}`))
	}
	parts = append(parts, []byte{']'})
	if r.Tools != nil {
		parts = append(parts, []byte(`,"tools":`), r.Tools)
		if r.NoTools {
			parts = append(parts, []byte(`,"tool_choice":{"type":"none"}`))
		}
	}
	return llm.HTTPRequest{
		Path:   "/v1/messages",
		Header: map[string]string{"x-api-key": m.APIKey, "anthropic-version": "2023-06-01"},
		Body:   append(parts, []byte{'}'}),
	}
}

// addCacheControl marks the last block of a body as the end of the cached
// prefix. It copies the body: the stored one must not change. Thinking blocks
// cannot carry the mark.
func addCacheControl(body []byte) []byte {
	var blocks []struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(slices.Concat([]byte{'['}, body, []byte{']'}), &blocks); err != nil || len(blocks) == 0 {
		return body
	}
	if t := blocks[len(blocks)-1].Type; t == "thinking" || t == "redacted_thinking" {
		return body
	}
	return slices.Concat(body[:len(body)-1], []byte(`,"cache_control":{"type":"ephemeral"}}`))
}

type usageWire struct {
	InputTokens              *int64 `json:"input_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
	OutputTokens             *int64 `json:"output_tokens"`
}

func (u *usageWire) applyInput(r *llm.Reply) {
	if u == nil || u.InputTokens == nil {
		return
	}
	total := *u.InputTokens
	if u.CacheReadInputTokens != nil {
		total += *u.CacheReadInputTokens
		r.Usage.Cached = *u.CacheReadInputTokens
	}
	if u.CacheCreationInputTokens != nil {
		total += *u.CacheCreationInputTokens
	}
	r.Usage.Input = total
}

type streamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		Usage *usageWire `json:"usage"`
	} `json:"message"`
	ContentBlock map[string]json.RawMessage `json:"content_block"`
	Delta        struct {
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *usageWire      `json:"usage"`
	Error json.RawMessage `json:"error"`
}

// block is one content block. fields holds its start event, so that parts this
// package does not know survive a replay.
type block struct {
	fields                           map[string]json.RawMessage
	text, thinking, signature, input strings.Builder
}

func (b *block) field(key string) (s string) {
	_ = json.Unmarshal(b.fields[key], &s)
	return s
}

func (b *block) arguments() string {
	if s := strings.TrimSpace(b.input.String()); s != "" {
		return s
	}
	if len(b.fields["input"]) > 0 {
		return string(b.fields["input"])
	}
	return "{}"
}

// encode returns the finished block, or nil when there is nothing to replay.
func (b *block) encode() json.RawMessage {
	switch b.field("type") {
	case "text":
		if b.text.Len() == 0 {
			return nil // the API rejects empty text
		}
		b.fields["text"] = llm.MustJSON(b.text.String())
	case "thinking":
		b.fields["thinking"] = llm.MustJSON(b.thinking.String())
		b.fields["signature"] = llm.MustJSON(b.signature.String())
	case "tool_use":
		b.fields["input"] = objectJSON(b.arguments())
	}
	return llm.MustJSON(b.fields)
}

func mapFinishReason(s string) string {
	switch s {
	case "end_turn", "stop_sequence":
		return "stop"
	case "max_tokens":
		return "length"
	case "tool_use":
		return "tool_calls"
	default:
		return s
	}
}

func (Messages) Parse(events *llm.Events, onText func(string)) (llm.Reply, error) {
	var reply llm.Reply
	var blocks []*block
	byIndex := map[int]*block{}
	for done := false; !done; {
		data, err := events.Next()
		if errors.Is(err, io.EOF) {
			return llm.Reply{}, fmt.Errorf("read model stream: %w", io.ErrUnexpectedEOF)
		}
		if err != nil {
			return llm.Reply{}, err
		}
		var ev streamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return llm.Reply{}, fmt.Errorf("decode model stream: %w", err)
		}
		switch ev.Type {
		case "message_start":
			ev.Message.Usage.applyInput(&reply)
		case "content_block_start":
			b := &block{fields: ev.ContentBlock}
			b.text.WriteString(b.field("text"))
			b.thinking.WriteString(b.field("thinking"))
			b.signature.WriteString(b.field("signature"))
			blocks = append(blocks, b)
			byIndex[ev.Index] = b
			if b.text.Len() > 0 {
				onText(b.text.String())
			}
		case "content_block_delta":
			b := byIndex[ev.Index]
			if b == nil {
				return llm.Reply{}, fmt.Errorf("decode model stream: block %d was never started", ev.Index)
			}
			b.text.WriteString(ev.Delta.Text)
			b.thinking.WriteString(ev.Delta.Thinking)
			b.signature.WriteString(ev.Delta.Signature)
			b.input.WriteString(ev.Delta.PartialJSON)
			if ev.Delta.Text != "" {
				onText(ev.Delta.Text)
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				reply.FinishReason = mapFinishReason(ev.Delta.StopReason)
			}
			if ev.Usage != nil && ev.Usage.OutputTokens != nil {
				reply.Usage.Output = *ev.Usage.OutputTokens
			}
			ev.Usage.applyInput(&reply)
		case "message_stop":
			done = true
		case "error":
			raw := ev.Error
			if len(raw) == 0 {
				raw = data
			}
			return llm.Reply{}, &llm.StreamError{Body: fmt.Sprintf("%.2048s", raw)}
		}
	}

	var replay []json.RawMessage
	thinks := false
	for _, b := range blocks {
		switch b.field("type") {
		case "text":
			reply.Content += b.text.String()
		case "thinking", "redacted_thinking":
			thinks = true
		case "tool_use":
			reply.ToolCalls = append(reply.ToolCalls, llm.ToolCall{ID: b.field("id"), Name: b.field("name"), Arguments: b.arguments()})
		}
		if raw := b.encode(); raw != nil {
			replay = append(replay, raw)
		}
	}
	if thinks {
		reply.Replay = llm.MustJSON(replay)
	}
	return reply, nil
}
