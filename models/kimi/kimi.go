// Package kimi knows the models of Kimi (Moonshot) and where its API differs
// from the OpenAI chat format.
package kimi

import (
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/MarioJames/nuevos/platform/llm"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() {
	llm.Register("kimi", protocol{Chat: llm.Chat{Reasoning: true}})
	llm.RegisterCards(cards)
}

// protocol speaks the OpenAI chat format as Moonshot accepts it. Thinking
// arrives as reasoning_content and goes back with the assistant message, which
// the embedded format already does: it writes an empty reasoning_content when
// a message has none, as Moonshot requires once thinking is on.
type protocol struct {
	llm.Chat
}

var _ llm.Protocol = protocol{}

// kind is how a model takes its thinking settings. The cards hold one model
// of each kind, plus -highspeed variants that behave like their base model.
type kind int

const (
	kindPlain  kind = iota // no thinking setting we know of
	kindEffort             // k3: thinking always on, strength in reasoning_effort, no thinking parameter
	kindNative             // k2.7-code: thinking always on, thinking.type enabled only
	kindToggle             // k2.6: thinking.type enabled or disabled
)

func leadingInt(s string) (int, string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return -1, s
	}
	v, _ := strconv.Atoi(s[:i])
	return v, s[i:]
}

// modelKind decides by the model name, as LobeHub's modelId.ts does.
func modelKind(name string) kind {
	n := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "moonshotai/")
	if !strings.HasPrefix(n, "kimi-k") {
		return kindPlain
	}
	major, rest := leadingInt(n[len("kimi-k"):])
	if major < 0 {
		return kindPlain
	}
	minor := -1
	if strings.HasPrefix(rest, ".") {
		minor, rest = leadingInt(rest[1:])
	}
	switch {
	case major >= 3:
		return kindEffort
	case major == 2 && strings.Contains(rest, "thinking"):
		return kindNative
	case major == 2 && minor >= 7 && strings.Contains(rest, "code"):
		return kindNative
	case major == 2 && minor >= 0:
		return kindToggle
	default:
		return kindPlain
	}
}

// kimiEffort maps an engine effort onto the three levels k3 accepts. Pairs of
// engine levels share a level, ties go to the higher one.
func kimiEffort(effort string) string {
	switch effort {
	case "minimal", "low":
		return "low"
	case "medium", "high":
		return "high"
	case "xhigh", "max":
		return "max"
	default:
		return "low" // unknown: cheapest accepted level, never a rejected one
	}
}

func (protocol) Check(m llm.Model) error {
	switch m.Thinking {
	case "", "adaptive", "off":
	default:
		return fmt.Errorf("unknown thinking %q", m.Thinking)
	}
	if m.Thinking != "" && modelKind(m.Name) == kindPlain {
		return errors.New("thinking is not a setting of this model")
	}
	return nil
}

func (p protocol) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	var effort, thinkingType string
	switch modelKind(m.Name) {
	case kindEffort:
		// k3 has no thinking parameter and cannot turn thinking off, so
		// "off" takes its cheapest level instead of any effort asked for.
		switch {
		case m.Thinking == "off":
			effort = "low"
		case m.Effort != "":
			effort = kimiEffort(m.Effort)
		}
	case kindNative:
		// Only "enabled" is accepted; "off" gets it too, there is no cheaper setting.
		if m.Thinking == "adaptive" || m.Thinking == "off" {
			thinkingType = "enabled"
		}
	case kindToggle:
		switch m.Thinking {
		case "adaptive":
			thinkingType = "enabled"
		case "off":
			thinkingType = "disabled"
		}
	}
	// The base format would send Effort as reasoning_effort itself. Clear it
	// and add the mapped member below, so k2 models, which have no
	// reasoning_effort, never send one. The output cap stays as the base
	// sends it: max_completion_tokens is what Moonshot documents for every
	// model here.
	base := m
	base.Effort = ""
	req := p.Chat.Build(base, r)
	if effort != "" {
		req.Add(llm.Field("reasoning_effort", effort))
	}
	if thinkingType != "" {
		req.Add(llm.Field("thinking", map[string]string{"type": thinkingType}))
	}
	return req
}
