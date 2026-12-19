// Package anthropic knows the models of Anthropic and where its API differs
// from the Anthropic Messages format.
package anthropic

import (
	_ "embed"
	"strings"

	"github.com/MarioJames/nuevos/platform/llm"
	wire "github.com/MarioJames/nuevos/platform/llm/anthropic"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() {
	llm.Register("claude", claude{})
	llm.RegisterCards(cards)
}

// claude speaks Anthropic's own Messages API. It embeds the plain wire
// format and changes only what Anthropic's models reject there: effort
// levels some models do not have, and turning thinking off on models
// that always think.
type claude struct {
	wire.Messages
}

var _ llm.Protocol = claude{}

// Check accepts every model; the settings layer already limits Thinking.
func (claude) Check(llm.Model) error { return nil }

func (p claude) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	effort := mappedEffort(m.Name, m.Effort)
	thinking := ""
	betweenTools := false
	switch m.Thinking {
	case "adaptive":
		thinking = "adaptive"
	case "off":
		switch kindFor(m.Name) {
		case kindDisabledOmitted:
			// Disabled thinking is a 400 at every effort on these
			// models. Omitting the member leaves their default
			// thinking on, so ask for the cheapest effort when the
			// caller named none.
			if effort == "" {
				effort = "low"
			}
		case kindBetweenTools:
			// Sonnet 5.5 takes between_tools instead of disabled,
			// and only at effort high or below.
			betweenTools = true
			effort = atMostHigh(effort)
		case kindDisabledUpToHigh:
			thinking = "off"
			effort = atMostHigh(effort)
		default:
			thinking = "off"
		}
	}
	// thinking holds the values the base Build reads: "adaptive" and "off"
	// (which it sends as disabled), or "" for no member. An unknown value
	// reaches here only when Check was skipped; sending nothing is safe.
	mm := m
	mm.Thinking = thinking
	mm.Effort = effort
	req := p.Messages.Build(mm, r)
	if betweenTools {
		req.Add(llm.Field("thinking", map[string]string{"type": "between_tools"}))
	}
	return req
}

// mappedEffort sends the nearest level the model accepts. minimal does
// not exist on Anthropic, and xhigh is missing on Opus 4.6 and Sonnet 4.6.
func mappedEffort(name, effort string) string {
	switch effort {
	case "minimal":
		return "low"
	case "low", "medium", "high", "max":
		return effort
	case "xhigh":
		if hasXHigh(name) {
			return "xhigh"
		}
		return "high"
	default:
		return ""
	}
}

func atMostHigh(effort string) string {
	if effort == "xhigh" || effort == "max" {
		return "high"
	}
	return effort
}

func hasXHigh(name string) bool {
	return !strings.HasPrefix(name, "claude-opus-4-6") &&
		!strings.HasPrefix(name, "claude-sonnet-4-6")
}

type thinkingKind int

const (
	kindDisabledAccepted thinkingKind = iota
	kindDisabledOmitted
	kindBetweenTools
	kindDisabledUpToHigh
)

// thinkingKinds is ordered longest prefix first so claude-opus-5-5 and
// claude-sonnet-5-5 match before claude-opus-5 and claude-sonnet-5.
var thinkingKinds = []struct {
	prefix string
	kind   thinkingKind
}{
	{"claude-sonnet-5-5", kindBetweenTools},
	{"claude-sonnet-4-6", kindDisabledAccepted},
	{"claude-fable-5-2", kindDisabledOmitted},
	{"claude-fable-5-1", kindDisabledOmitted},
	{"claude-haiku-5-5", kindDisabledUpToHigh},
	{"claude-opus-5-5", kindDisabledOmitted},
	{"claude-opus-4-8", kindDisabledAccepted},
	{"claude-opus-4-7", kindDisabledAccepted},
	{"claude-opus-4-6", kindDisabledAccepted},
	{"claude-sonnet-5", kindDisabledAccepted},
	{"claude-fable-5", kindDisabledOmitted},
	{"claude-opus-5", kindDisabledUpToHigh},
}

// kindFor decides what sending thinking "off" must turn into for a model,
// by longest-prefix match for models in the pack and by the newest model
// of the family for an unknown future claude-* id.
func kindFor(name string) thinkingKind {
	for _, row := range thinkingKinds {
		if strings.HasPrefix(name, row.prefix) {
			return row.kind
		}
	}
	// Unknown future id: the newest model of its family. Sonnet's newest
	// takes between_tools, Haiku's newest takes disabled only up to high,
	// and the rest (Opus, Fable, Mythos and any other family) follow the
	// newest model overall, which rejects disabled outright.
	switch {
	case strings.Contains(name, "sonnet"):
		return kindBetweenTools
	case strings.Contains(name, "haiku"):
		return kindDisabledUpToHigh
	default:
		return kindDisabledOmitted
	}
}
