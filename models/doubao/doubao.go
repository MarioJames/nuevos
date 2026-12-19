// Package doubao knows the models of Doubao Seed (Volcengine Ark) and where its API differs
// from the OpenAI chat format.
package doubao

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/MarioJames/nuevos/platform/llm"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() {
	llm.Register("doubao", doubao{llm.Chat{Reasoning: true}})
	llm.RegisterCards(cards)
}

// doubao speaks Ark chat completions. It embeds the plain chat format and
// changes only what Ark differs in: the thinking switch, the effort levels
// every model here accepts, the output cap Ark needs sent explicitly, and
// the encrypted thinking cipher several models return for tool-call turns.
type doubao struct {
	llm.Chat
}

var _ llm.Protocol = doubao{}

// Check refuses a thinking value that is not one of the settings values.
// Ark has no "adaptive" (it rejects the word outright), but Build honours
// it by sending "enabled", so it is accepted here. "off" is honoured by
// sending "disabled".
func (doubao) Check(m llm.Model) error {
	switch m.Thinking {
	case "", "adaptive", "off":
		return nil
	default:
		return fmt.Errorf("thinking %q is not a setting of this protocol", m.Thinking)
	}
}

func (p doubao) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	// Ark's thinking types are only enabled and disabled, and enabled is
	// its default on these models. An unknown value reaches here only
	// when Check was skipped; sending nothing is safe.
	thinking := ""
	switch m.Thinking {
	case "adaptive":
		thinking = "enabled"
	case "off":
		thinking = "disabled"
	}
	effort := mappedEffort(m.Effort)
	if thinking == "disabled" {
		// Ark rejects a reasoning_effort other than "minimal" together
		// with disabled thinking, so thinking off drops the effort.
		effort = ""
	}
	if r.MaxOutputTokens <= 0 {
		// Without an explicit cap Ark stops the answer at its small
		// default length, which cuts long answers and tool arguments.
		r.MaxOutputTokens = m.MaxOutputTokens
	}
	mm := m
	mm.Effort = effort
	req := p.Chat.Build(mm, r)
	if thinking != "" {
		req.Add(llm.Field("thinking", map[string]string{"type": thinking}))
	}
	return req
}

// mappedEffort sends the nearest level these models accept. They take
// minimal, low, medium and high; xhigh and max settle at high.
func mappedEffort(effort string) string {
	switch effort {
	case "minimal", "low", "medium", "high":
		return effort
	case "xhigh", "max":
		return "high"
	default:
		return ""
	}
}

// thinkingReplay is what Parse stores and Encode sends back. reasoning is
// the reasoning_content text; encrypted is the encrypted_content cipher
// the summary models return instead of the raw thinking.
type thinkingReplay struct {
	Reasoning string `json:"reasoning_content,omitempty"`
	Encrypted string `json:"encrypted_content,omitempty"`
}

// replayOf reads a stored replay. A plain JSON string is the reasoning
// text alone, the format the base chat protocol stores.
func replayOf(raw json.RawMessage) thinkingReplay {
	var r thinkingReplay
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return r
	}
	if t[0] == '"' {
		_ = json.Unmarshal(t, &r.Reasoning)
		return r
	}
	_ = json.Unmarshal(t, &r)
	return r
}

func (p doubao) Encode(m llm.Message) llm.Encoded {
	r := replayOf(m.Replay)
	// The base protocol reads the reasoning text from Replay as a JSON
	// string, so hand it that form and add the cipher member it lacks.
	msg := m
	msg.Replay = llm.MustJSON(r.Reasoning)
	enc := p.Chat.Encode(msg)
	if m.Role != "assistant" || r.Encrypted == "" || len(enc.Body) == 0 {
		return enc
	}
	body := enc.Body
	enc.Body = slices.Concat(body[:len(body)-1], llm.Field("encrypted_content", r.Encrypted), []byte{'}'})
	return enc
}

type streamToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type streamChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Delta struct {
			Content   string           `json:"content"`
			Reasoning string           `json:"reasoning_content"`
			Encrypted string           `json:"encrypted_content"`
			ToolCalls []streamToolCall `json:"tool_calls"`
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

func (doubao) Parse(events *llm.Events, onText func(string)) (llm.Reply, error) {
	var reply llm.Reply
	var text, reasoning strings.Builder
	var encrypted string
	var calls llm.Calls
	for {
		data, err := events.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return llm.Reply{}, err
		}
		var chunk streamChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			return llm.Reply{}, fmt.Errorf("decode model stream: %w", err)
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return llm.Reply{}, &llm.StreamError{Body: fmt.Sprintf("%.2048s", chunk.Error)}
		}
		if chunk.Usage != nil {
			reply.Usage = llm.Usage{Input: chunk.Usage.PromptTokens, Cached: chunk.Usage.PromptTokensDetails.CachedTokens, Output: chunk.Usage.CompletionTokens}
		}
		for _, choice := range chunk.Choices {
			if s := choice.Delta.Content; s != "" {
				text.WriteString(s)
				onText(s)
			}
			reasoning.WriteString(choice.Delta.Reasoning)
			if choice.Delta.Encrypted != "" {
				// Ark sends the cipher complete in one chunk, after
				// the thinking and before the answer.
				encrypted = choice.Delta.Encrypted
			}
			for _, d := range choice.Delta.ToolCalls {
				calls.Add(d.Index, d.ID, d.Function.Name, d.Function.Arguments)
			}
			if choice.FinishReason != "" {
				reply.FinishReason = choice.FinishReason
			}
		}
	}
	// Every complete answer has a finish reason.
	if reply.FinishReason == "" {
		return llm.Reply{}, fmt.Errorf("read model stream: %w", io.ErrUnexpectedEOF)
	}
	reply.Content, reply.ToolCalls = text.String(), calls.Done()
	if reasoning.Len() > 0 || encrypted != "" {
		reply.Replay = llm.MustJSON(thinkingReplay{Reasoning: reasoning.String(), Encrypted: encrypted})
	}
	return reply, nil
}
