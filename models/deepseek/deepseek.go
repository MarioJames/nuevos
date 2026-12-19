// Package deepseek knows the models of DeepSeek and where its API differs
// from the OpenAI chat format.
package deepseek

import (
	_ "embed"
	"fmt"

	"github.com/MarioJames/nuevos/platform/llm"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

type protocol struct{ llm.Chat }

var _ llm.Protocol = protocol{}

func init() {
	llm.Register("deepseek", protocol{llm.Chat{Reasoning: true}})
	llm.RegisterCards(cards)
}

func (protocol) Check(m llm.Model) error {
	switch m.Thinking {
	case "", "adaptive", "off":
		return nil
	default:
		return fmt.Errorf("unsupported thinking %q", m.Thinking)
	}
}

// mapEffort maps llm.Efforts to the canonical levels DeepSeek documents
// (low, high, max). Unknown values are dropped so a request is never rejected.
func mapEffort(effort string) string {
	switch effort {
	case "minimal", "low":
		return "low"
	case "medium", "high", "xhigh":
		return "high"
	case "max":
		return "max"
	default:
		return ""
	}
}

type thinkingField struct {
	Type string `json:"type"`
}

func (p protocol) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	maxTokens := r.MaxOutputTokens
	r.MaxOutputTokens = 0
	thinking := m.Thinking
	if thinking == "off" {
		// DeepSeek rejects reasoning_effort when thinking is explicitly disabled.
		m.Effort = ""
	} else {
		m.Effort = mapEffort(m.Effort)
	}
	req := p.Chat.Build(m, r)
	var extra [][]byte
	// DeepSeek uses max_tokens rather than max_completion_tokens.
	if maxTokens > 0 {
		extra = append(extra, llm.Field("max_tokens", maxTokens))
	}
	switch thinking {
	case "adaptive":
		extra = append(extra, llm.Field("thinking", thinkingField{Type: "enabled"}))
	case "off":
		extra = append(extra, llm.Field("thinking", thinkingField{Type: "disabled"}))
	}
	if len(extra) > 0 {
		req.Add(extra...)
	}
	return req
}
