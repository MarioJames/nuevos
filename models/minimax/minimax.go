// Package minimax knows the models of MiniMax and where its API differs
// from the OpenAI chat format.
//
// All models go to the OpenAI-compatible endpoint
// (https://api.minimaxi.com/v1/chat/completions), which is LobeHub's
// default route for this provider and the route the provider documents
// for M4, M3.1 Flash and M3. The Anthropic-compatible endpoint serves
// the same models, but the chat endpoint round-trips interleaved
// thinking with tool calls for every model here, so no model needs it.
//
// Two thinking fields exist on the chat endpoint. M4 and M3.1 Flash
// return thinking in reasoning_content and want it back there; the
// other models return it in reasoning_details entries and want it
// back in that shape. Parse records whichever field arrived and
// Encode sends it back in the same field, so one protocol covers
// both without knowing the model.
package minimax

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/MarioJames/nuevos/platform/llm"
)

var _ llm.Protocol = chatProtocol{}

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() {
	llm.Register("minimax", chatProtocol{Chat: llm.Chat{Reasoning: true}})
	llm.RegisterCards(cards)
}

// chatProtocol speaks the OpenAI chat format with MiniMax's changes.
type chatProtocol struct {
	llm.Chat
}

type modelKind int

const (
	kindLegacy modelKind = iota
	kindM3
	kindAlwaysThinking
)

// modelKindOf classifies a model by MiniMax-M<major>[.<minor>] with any
// suffix. Version >= 3.1 (and any unparseable MiniMax-M name with major
// above 3) gets the always-thinking behavior, 3.0 is the M3 kind, and
// 2.x or anything else (such as M2-her) is legacy.
func modelKindOf(name string) modelKind {
	rest, ok := strings.CutPrefix(strings.ToLower(name), "minimax-m")
	if !ok {
		return kindLegacy
	}
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	major, err := strconv.Atoi(rest[:i])
	if err != nil {
		return kindLegacy
	}
	if major > 3 {
		return kindAlwaysThinking
	}
	if major < 3 {
		return kindLegacy
	}
	if minorPart, ok := strings.CutPrefix(rest[i:], "."); ok {
		j := 0
		for j < len(minorPart) && minorPart[j] >= '0' && minorPart[j] <= '9' {
			j++
		}
		if minor, err := strconv.Atoi(minorPart[:j]); err == nil && minor >= 1 {
			return kindAlwaysThinking
		}
	}
	return kindM3
}

// mappedEffort maps an engine effort to the nearest level an
// always-thinking model accepts (low, medium, high, xhigh, max).
// minimal has no counterpart and goes to low. An unknown value maps
// to "" so nothing the provider rejects is ever sent.
func mappedEffort(effort string) string {
	switch effort {
	case "minimal", "low":
		return "low"
	case "medium", "high", "xhigh", "max":
		return effort
	}
	return ""
}

func (chatProtocol) Check(m llm.Model) error {
	switch m.Thinking {
	case "", "adaptive", "off":
		return nil
	}
	return fmt.Errorf("thinking %q is not a setting of this protocol", m.Thinking)
}

func (p chatProtocol) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	b, br := m, r
	kind := modelKindOf(m.Name)
	// The base Build sends tool_choice itself; adding our own member
	// at the end keeps one fixed member order for every model kind.
	br.NoTools = false
	if kind == kindAlwaysThinking {
		b.Effort = mappedEffort(m.Effort)
		if b.Effort == "" && m.Effort == "" && m.Thinking == "off" {
			// Thinking cannot be turned off here; the cheapest
			// accepted setting is effort low. An explicit effort
			// wins over thinking off when both are set.
			b.Effort = "low"
		}
		// The base sends max_completion_tokens, which is the limit
		// field these models take.
	} else {
		// M3 has no depth tuning and ignores reasoning_effort; the
		// M2 models have no effort setting at all.
		b.Effort = ""
		if kind == kindLegacy {
			// Legacy models take max_tokens, not
			// max_completion_tokens; send it below.
			br.MaxOutputTokens = 0
		}
	}
	req := p.Chat.Build(b, br)
	if kind != kindAlwaysThinking {
		if r.MaxOutputTokens > 0 && kind == kindLegacy {
			req.Add(llm.Field("max_tokens", r.MaxOutputTokens))
		}
		// Always-thinking models take no thinking member. The rest
		// take adaptive or disabled; omitted keeps the provider
		// default (on for M3 on this endpoint).
		switch m.Thinking {
		case "off":
			req.Add(llm.Field("thinking", map[string]string{"type": "disabled"}))
		case "adaptive":
			req.Add(llm.Field("thinking", map[string]string{"type": "adaptive"}))
		}
	}
	// reasoning_split separates thinking from the answer text so it
	// arrives in its own field; LobeHub sends it for every model.
	req.Add(llm.Field("reasoning_split", true))
	if r.NoTools && r.Tools != nil {
		req.Add(llm.Field("tool_choice", "none"))
	}
	return req
}

// thinkingReplay is what Parse stores in Reply.Replay: the thinking
// text in whichever field the model used.
type thinkingReplay struct {
	Content string `json:"content,omitempty"`
	Details string `json:"details,omitempty"`
}

type wireFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function wireFunction `json:"function"`
}

// reasoningDetail is one reasoning_details entry. The provider wants
// the whole thinking text as a single entry in this shape.
type reasoningDetail struct {
	Format string `json:"format"`
	ID     string `json:"id"`
	Index  int    `json:"index"`
	Text   string `json:"text"`
	Type   string `json:"type"`
}

type wireMessage struct {
	Role             string            `json:"role"`
	Content          any               `json:"content"`
	ReasoningContent *string           `json:"reasoning_content,omitempty"`
	ReasoningDetails []reasoningDetail `json:"reasoning_details,omitempty"`
	ToolCalls        []wireCall        `json:"tool_calls,omitempty"`
	ToolCallID       string            `json:"tool_call_id,omitempty"`
}

type wirePart struct {
	Type     string   `json:"type"`
	Text     string   `json:"text,omitempty"`
	ImageURL *wireURL `json:"image_url,omitempty"`
}

type wireURL struct {
	URL string `json:"url"`
}

func (chatProtocol) Encode(m llm.Message) llm.Encoded {
	w := wireMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
	if m.Role == "assistant" {
		var replay thinkingReplay
		if err := json.Unmarshal(m.Replay, &replay); err != nil {
			// A plain JSON string is thinking from the base chat
			// format; send it back as reasoning_content.
			var text string
			if err := json.Unmarshal(m.Replay, &text); err == nil {
				replay.Content = text
			}
		}
		if replay.Content != "" {
			w.ReasoningContent = &replay.Content
		}
		if replay.Details != "" {
			w.ReasoningDetails = []reasoningDetail{{
				Format: "MiniMax-response-v1",
				ID:     "reasoning-text-0",
				Index:  0,
				Text:   replay.Details,
				Type:   "reasoning.text",
			}}
		}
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
	return llm.Encoded{Body: llm.MustJSON(w)}
}

type streamChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Delta struct {
			Content          string            `json:"content"`
			ReasoningContent string            `json:"reasoning_content"`
			ReasoningDetails []reasoningDetail `json:"reasoning_details"`
			ToolCalls        []streamToolCall  `json:"tool_calls"`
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

type streamToolCall struct {
	Index    int          `json:"index"`
	ID       string       `json:"id"`
	Function wireFunction `json:"function"`
}

func (chatProtocol) Parse(events *llm.Events, onText func(string)) (llm.Reply, error) {
	var reply llm.Reply
	var text strings.Builder
	var replay thinkingReplay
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
			reply.Usage = llm.Usage{
				Input:  chunk.Usage.PromptTokens,
				Cached: chunk.Usage.PromptTokensDetails.CachedTokens,
				Output: chunk.Usage.CompletionTokens,
			}
		}
		for _, choice := range chunk.Choices {
			if s := choice.Delta.Content; s != "" {
				text.WriteString(s)
				onText(s)
			}
			replay.Content += choice.Delta.ReasoningContent
			for _, d := range choice.Delta.ReasoningDetails {
				replay.Details += d.Text
			}
			for _, d := range choice.Delta.ToolCalls {
				calls.Add(d.Index, d.ID, d.Function.Name, d.Function.Arguments)
			}
			if choice.FinishReason != "" {
				reply.FinishReason = choice.FinishReason
			}
		}
	}
	// Some responses omit [DONE], but every complete answer has a finish reason.
	if reply.FinishReason == "" {
		return llm.Reply{}, fmt.Errorf("read model stream: %w", io.ErrUnexpectedEOF)
	}
	reply.Content, reply.ToolCalls = text.String(), calls.Done()
	if replay.Content != "" || replay.Details != "" {
		reply.Replay = llm.MustJSON(replay)
	}
	return reply, nil
}
