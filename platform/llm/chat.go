package llm

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Chat speaks the OpenAI chat completions format. The zero value is the
// format as OpenAI defines it; the fields turn on what providers added.
type Chat struct {
	// Reasoning reads the thinking text that providers send as
	// reasoning_content and sends it back with the assistant message it came
	// with. Such providers want the field on every assistant message once
	// thinking is on, so one without thinking text gets an empty one.
	Reasoning bool
}

func (Chat) Wire() string { return WireChat }

// Check refuses thinking: the format itself has no switch for it.
func (Chat) Check(m Model) error {
	if m.Thinking != "" {
		return errors.New("thinking is not a setting of this protocol")
	}
	return nil
}

type wireFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireCall struct {
	Index    int          `json:"index,omitempty"`
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function wireFunction `json:"function"`
}

type wireMessage struct {
	Role       string     `json:"role"`
	Content    any        `json:"content"` // text, or []wirePart
	Reasoning  *string    `json:"reasoning_content,omitempty"`
	ToolCalls  []wireCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type wirePart struct {
	Type     string   `json:"type"`
	Text     string   `json:"text,omitempty"`
	ImageURL *wireURL `json:"image_url,omitempty"`
}

type wireURL struct {
	URL string `json:"url"`
}

func (c Chat) Encode(m Message) Encoded {
	w := wireMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
	if c.Reasoning && m.Role == "assistant" {
		var text string
		_ = json.Unmarshal(m.Replay, &text) // Replay is the thinking text as a JSON string
		w.Reasoning = &text
	}
	for _, c := range m.ToolCalls {
		w.ToolCalls = append(w.ToolCalls, wireCall{ID: c.ID, Type: "function", Function: wireFunction{c.Name, c.Arguments}})
	}
	if len(m.Images) > 0 {
		var parts []wirePart
		for _, i := range m.Images {
			parts = append(parts, wirePart{Type: "image_url", ImageURL: &wireURL{i.URL()}})
		}
		if m.Content != "" {
			parts = append(parts, wirePart{Type: "text", Text: m.Content})
		}
		w.Content = parts
	}
	return Encoded{Body: MustJSON(w)}
}

func (Chat) ReplayBoundToHistory() bool { return false }

func (Chat) EncodeTools(tools []Tool) []byte {
	if len(tools) == 0 {
		return nil
	}
	type wireTool struct {
		Type     string `json:"type"`
		Function Tool   `json:"function"`
	}
	out := make([]wireTool, len(tools))
	for i, t := range tools {
		out[i] = wireTool{"function", t}
	}
	return MustJSON(out)
}

func (Chat) Build(m Model, r Request) HTTPRequest {
	parts := make([][]byte, 0, 2*len(r.Messages)+8)
	parts = append(parts, []byte(`{"model":`), MustJSON(m.Name),
		[]byte(`,"stream":true,"stream_options":{"include_usage":true},"messages":[`))
	if r.System != "" {
		parts = append(parts, MustJSON(wireMessage{Role: "system", Content: r.System}), []byte{','})
	}
	parts = append(JoinBodies(parts, r.Messages), []byte{']'})
	if m.Effort != "" {
		parts = append(parts, []byte(`,"reasoning_effort":`), MustJSON(m.Effort))
	}
	if r.MaxOutputTokens > 0 {
		parts = append(parts, []byte(`,"max_completion_tokens":`), []byte(strconv.FormatInt(r.MaxOutputTokens, 10)))
	}
	if r.Tools != nil {
		parts = append(parts, []byte(`,"tools":`), r.Tools)
		if r.NoTools {
			parts = append(parts, []byte(`,"tool_choice":"none"`))
		}
	}
	return HTTPRequest{
		Path:   "/chat/completions",
		Header: map[string]string{"Authorization": "Bearer " + m.APIKey},
		Body:   append(parts, []byte{'}'}),
	}
}

type chatChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Delta struct {
			Content   string     `json:"content"`
			Reasoning string     `json:"reasoning_content"`
			ToolCalls []wireCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int64 `json:"prompt_tokens"`
		CompletionTokens    int64 `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

func (c Chat) Parse(events *Events, onText func(string)) (Reply, error) {
	var reply Reply
	var text, reasoning strings.Builder
	var calls Calls
	for {
		data, err := events.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Reply{}, err
		}
		var chunk chatChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			return Reply{}, fmt.Errorf("decode model stream: %w", err)
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return Reply{}, &StreamError{fmt.Sprintf("%.2048s", chunk.Error)}
		}
		if chunk.Usage != nil {
			reply.Usage = Usage{chunk.Usage.PromptTokens, chunk.Usage.PromptTokensDetails.CachedTokens, chunk.Usage.CompletionTokens}
		}
		for _, choice := range chunk.Choices {
			if s := choice.Delta.Content; s != "" {
				text.WriteString(s)
				onText(s)
			}
			if c.Reasoning {
				reasoning.WriteString(choice.Delta.Reasoning)
			}
			for _, d := range choice.Delta.ToolCalls {
				calls.Add(d.Index, d.ID, d.Function.Name, d.Function.Arguments)
			}
			if choice.FinishReason != "" {
				reply.FinishReason = choice.FinishReason
			}
		}
	}
	// Some providers omit [DONE], but every complete answer has a finish reason.
	if reply.FinishReason == "" {
		return Reply{}, fmt.Errorf("read model stream: %w", io.ErrUnexpectedEOF)
	}
	reply.Content, reply.ToolCalls = text.String(), calls.Done()
	if reasoning.Len() > 0 {
		reply.Replay = MustJSON(reasoning.String())
	}
	return reply, nil
}

// Calls joins the fragments of tool calls in a chat stream. Arguments arrive
// split over many chunks, and some providers send several calls under the
// same index. A protocol that reads the stream itself uses it too.
type Calls struct {
	calls []*pendingCall
	byIdx map[int]*pendingCall
}

type pendingCall struct {
	id, name string
	args     strings.Builder
}

// Add takes one fragment: the index of the call in the answer and whatever
// of its id, name and arguments the chunk carries.
func (b *Calls) Add(index int, id, name, arguments string) {
	cur := b.byIdx[index]
	if cur == nil || (id != "" && cur.id != "" && id != cur.id) {
		cur = &pendingCall{}
		b.calls = append(b.calls, cur)
		if b.byIdx == nil {
			b.byIdx = map[int]*pendingCall{}
		}
		b.byIdx[index] = cur
	}
	if id != "" {
		cur.id = id
	}
	if name != "" {
		cur.name = name
	}
	cur.args.WriteString(arguments)
}

// Done returns the calls in the order they began.
func (b *Calls) Done() []ToolCall {
	var out []ToolCall
	seen := map[string]bool{"": true}
	for _, c := range b.calls {
		t := ToolCall{ID: c.id, Name: c.name, Arguments: strings.TrimSpace(c.args.String())}
		if seen[t.ID] { // some providers leave IDs out or repeat them
			t.ID = "call_" + rand.Text()
		}
		seen[t.ID] = true
		if t.Arguments == "" {
			t.Arguments = "{}"
		}
		out = append(out, t)
	}
	return out
}
