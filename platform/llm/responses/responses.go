// Package responses speaks the OpenAI Responses format.
package responses

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/MarioJames/nuevos/platform/llm"
)

// Responses speaks the OpenAI Responses API.
type Responses struct{}

func init() { llm.Register("openai-responses", Responses{}) }

func (Responses) Wire() string { return llm.WireResponses }

// Check refuses thinking: the format has effort only.
func (Responses) Check(m llm.Model) error {
	if m.Thinking != "" {
		return errors.New("thinking is not a setting of this protocol")
	}
	return nil
}

var _ llm.Protocol = Responses{}

type wirePart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

type wireMessage struct {
	Type    string     `json:"type"`
	Role    string     `json:"role"`
	Content []wirePart `json:"content"`
}

type wireFunctionCall struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireFunctionOutput struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

func (Responses) Encode(m llm.Message) llm.Encoded {
	switch m.Role {
	case "tool":
		return llm.Encoded{Body: llm.MustJSON(wireFunctionOutput{
			Type:   "function_call_output",
			CallID: m.ToolCallID,
			Output: m.Content,
		})}
	case "assistant":
		if raw := bytes.TrimSpace(m.Replay); len(raw) > 0 && string(raw) != "null" {
			if len(raw) >= 2 && raw[0] == '[' && raw[len(raw)-1] == ']' {
				raw = raw[1 : len(raw)-1]
			}
			return llm.Encoded{Body: raw}
		}
		var items [][]byte
		if m.Content != "" {
			items = append(items, llm.MustJSON(wireMessage{
				Type:    "message",
				Role:    "assistant",
				Content: []wirePart{{Type: "output_text", Text: m.Content}},
			}))
		}
		for _, c := range m.ToolCalls {
			items = append(items, llm.MustJSON(wireFunctionCall{
				Type:      "function_call",
				CallID:    c.ID,
				Name:      c.Name,
				Arguments: c.Arguments,
			}))
		}
		// An assistant turn with nothing to say still needs an item so the
		// comma-joined input array stays valid.
		if len(items) == 0 {
			items = append(items, llm.MustJSON(wireMessage{
				Type:    "message",
				Role:    "assistant",
				Content: []wirePart{{Type: "output_text", Text: "(no content)"}},
			}))
		}
		return llm.Encoded{Body: bytes.Join(items, []byte{','})}
	default:
		var parts []wirePart
		for _, i := range m.Images {
			parts = append(parts, wirePart{Type: "input_image", ImageURL: i.URL()})
		}
		if m.Content != "" || len(parts) == 0 {
			parts = append(parts, wirePart{Type: "input_text", Text: m.Content})
		}
		return llm.Encoded{Body: llm.MustJSON(wireMessage{Type: "message", Role: "user", Content: parts})}
	}
}

func (Responses) ReplayBoundToHistory() bool { return false }

func (Responses) EncodeTools(tools []llm.Tool) []byte {
	if len(tools) == 0 {
		return nil
	}
	type wireTool struct {
		Type        string          `json:"type"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
		Strict      bool            `json:"strict"`
	}
	out := make([]wireTool, len(tools))
	for i, t := range tools {
		params := bytes.TrimSpace(t.Parameters)
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object"}`)
		}
		out[i] = wireTool{
			Type:        "function",
			Name:        t.Name,
			Description: t.Description,
			Parameters:  params,
			Strict:      false,
		}
	}
	return llm.MustJSON(out)
}

func (Responses) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	parts := make([][]byte, 0, 2*len(r.Messages)+16)
	parts = append(parts, []byte(`{"model":`), llm.MustJSON(m.Name),
		[]byte(`,"stream":true,"store":false,"include":["reasoning.encrypted_content"]`))
	if m.Effort != "" {
		parts = append(parts, []byte(`,"reasoning":{"effort":`), llm.MustJSON(m.Effort), []byte{'}'})
	}
	if r.System != "" {
		parts = append(parts, []byte(`,"instructions":`), llm.MustJSON(r.System))
	}
	parts = append(parts, []byte(`,"input":[`))
	parts = append(llm.JoinBodies(parts, r.Messages), []byte{']'})
	if r.Tools != nil {
		parts = append(parts, []byte(`,"tools":`), r.Tools)
		if r.NoTools {
			parts = append(parts, []byte(`,"tool_choice":"none"`))
		}
	}
	maxTokens := m.MaxOutputTokens
	if r.MaxOutputTokens > 0 {
		maxTokens = r.MaxOutputTokens
	}
	if maxTokens > 0 {
		parts = append(parts, []byte(`,"max_output_tokens":`), []byte(strconv.FormatInt(maxTokens, 10)))
	}
	return llm.HTTPRequest{
		Path:   "/responses",
		Header: map[string]string{"Authorization": "Bearer " + m.APIKey},
		Body:   append(parts, []byte{'}'}),
	}
}

type streamEvent struct {
	Type     string          `json:"type"`
	Delta    string          `json:"delta"`
	Item     json.RawMessage `json:"item"`
	Error    json.RawMessage `json:"error"`
	Response struct {
		Error             json.RawMessage `json:"error"`
		IncompleteDetails struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage *wireUsage `json:"usage"`
	} `json:"response"`
}

type wireUsage struct {
	InputTokens        int64 `json:"input_tokens"`
	InputTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokens int64 `json:"output_tokens"`
}

type outputItem struct {
	Type    string `json:"type"`
	Content []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	} `json:"content"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func (Responses) Parse(events *llm.Events, onText func(string)) (llm.Reply, error) {
	var reply llm.Reply
	var content bytes.Buffer
	var doneItems []json.RawMessage
	var calls []llm.ToolCall
	hasReasoning := false
	terminal := false
	incomplete := false
	reason := ""

loop:
	for {
		data, err := events.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return llm.Reply{}, err
		}
		var ev streamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return llm.Reply{}, fmt.Errorf("decode model stream: %w", err)
		}
		switch ev.Type {
		case "response.output_text.delta":
			if ev.Delta != "" {
				onText(ev.Delta)
			}
		case "response.output_item.done":
			raw := append([]byte(nil), bytes.TrimSpace(ev.Item)...)
			doneItems = append(doneItems, raw)
			var item outputItem
			if err := json.Unmarshal(raw, &item); err != nil {
				return llm.Reply{}, fmt.Errorf("decode model stream: %w", err)
			}
			switch item.Type {
			case "message":
				for _, part := range item.Content {
					switch part.Type {
					case "output_text":
						content.WriteString(part.Text)
					case "refusal":
						content.WriteString(part.Refusal)
					}
				}
			case "function_call":
				args := item.Arguments
				if args == "" {
					args = "{}"
				}
				calls = append(calls, llm.ToolCall{ID: item.CallID, Name: item.Name, Arguments: args})
			case "reasoning":
				hasReasoning = true
			}
		case "response.completed", "response.incomplete":
			if ev.Response.Usage != nil {
				u := ev.Response.Usage
				reply.Usage = llm.Usage{
					Input:  u.InputTokens,
					Cached: u.InputTokensDetails.CachedTokens,
					Output: u.OutputTokens,
				}
			}
			terminal = true
			if ev.Type == "response.incomplete" {
				incomplete = true
				reason = ev.Response.IncompleteDetails.Reason
			}
			break loop
		case "response.failed":
			raw := ev.Response.Error
			if !isSet(raw) {
				raw = ev.Error
			}
			if !isSet(raw) {
				raw = data
			}
			return llm.Reply{}, &llm.StreamError{Body: truncate(raw)}
		case "error":
			raw := ev.Error
			if !isSet(raw) {
				raw = data
			}
			return llm.Reply{}, &llm.StreamError{Body: truncate(raw)}
		}
	}
	if !terminal {
		return llm.Reply{}, fmt.Errorf("read model stream: %w", io.ErrUnexpectedEOF)
	}
	reply.Content = content.String()
	reply.ToolCalls = calls
	if hasReasoning {
		var replay bytes.Buffer
		replay.WriteByte('[')
		for i, item := range doneItems {
			if i > 0 {
				replay.WriteByte(',')
			}
			replay.Write(item)
		}
		replay.WriteByte(']')
		reply.Replay = replay.Bytes()
	}
	switch {
	case len(calls) > 0:
		reply.FinishReason = "tool_calls"
	case !incomplete:
		reply.FinishReason = "stop"
	case reason == "max_output_tokens":
		reply.FinishReason = "length"
	case reason != "":
		reply.FinishReason = reason
	default:
		reply.FinishReason = "stop"
	}
	return reply, nil
}

func isSet(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && string(t) != "null"
}

func truncate(raw []byte) string {
	if len(raw) > 2048 {
		raw = raw[:2048]
	}
	return string(raw)
}
