// Package openai knows the models of OpenAI and where its API differs
// from the OpenAI Responses format.
package openai

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/MarioJames/nuevos/platform/llm"
	"github.com/MarioJames/nuevos/platform/llm/responses"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

func init() {
	llm.Register("openai", protocol{})
	llm.RegisterCards(cards)
}

// protocol speaks OpenAI's Responses API. It embeds the plain format and
// changes only what OpenAI's models reject there: effort levels some models
// do not have, and turning thinking off on models that cannot.
type protocol struct {
	responses.Responses
}

var _ llm.Protocol = protocol{}

// Check refuses a thinking value this provider has no switch for. The
// settings layer already limits Thinking to "", "adaptive" and "off";
// "off" is honoured on every model by Build, so it is accepted here.
func (protocol) Check(m llm.Model) error {
	switch m.Thinking {
	case "", "adaptive", "off":
		return nil
	default:
		return fmt.Errorf("thinking %q is not a setting of this protocol", m.Thinking)
	}
}

// effortLevels are the reasoning.effort values each model accepts, lowest
// first, from LobeHub's model list cards. "none" follows modelId.ts's
// supportsGPTResponsesReasoningEffortNone and is left out where the two
// disagree (the cards for GPT-6 Luna/Sol list it, but GPT-6 removed it
// except on GPT-6.1 Terra). An empty list means the model takes no effort
// setting and Build sends none. Names are looked up by the longest key
// that prefixes them (see levelsFor), so dated snapshots share their
// model's levels.
var effortLevels = map[string][]string{
	"gpt-6.3-astra":       {"low", "medium", "high", "xhigh", "max"},
	"gpt-6.2-astra":       {"low", "medium", "high", "xhigh", "max"},
	"gpt-6.2-sol":         {"low", "medium", "high", "xhigh", "max"},
	"gpt-6.1-terra":       {"none", "low", "medium", "high", "xhigh", "max"},
	"gpt-6.1-sol":         {"low", "medium", "high", "xhigh", "max"},
	"gpt-6-luna":          {"low", "medium", "high", "xhigh", "max"},
	"gpt-6-sol":           {"low", "medium", "high", "xhigh", "max"},
	"gpt-6-astra":         {"low", "medium", "high", "xhigh", "max"},
	"gpt-5.6-luna":        {"none", "low", "medium", "high", "xhigh", "max"},
	"gpt-5.6-sol":         {"none", "low", "medium", "high", "xhigh", "max"},
	"gpt-5.6-terra":       {"none", "low", "medium", "high", "xhigh", "max"},
	"chat-latest":         {},
	"gpt-5.5":             {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.5-pro":         {"medium", "high", "xhigh"},
	"gpt-5.4-mini":        {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.4-nano":        {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.4":             {"none", "low", "medium", "high", "xhigh"},
	"gpt-5.4-pro":         {"medium", "high", "xhigh"},
	"gpt-5.3-chat-latest": {},
	"gpt-5.3-codex":       {"low", "medium", "high", "xhigh"},
}

// efforts is the order of the engine's effort levels, weakest first.
var efforts = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// levelsFor returns the accepted levels for a model name: those of the
// longest table key that is a prefix of the name, so a dated snapshot
// such as gpt-6.3-astra-2026-12-01 takes its base model's levels. A name
// matching no key (the next generation, or a model configured with this
// protocol and no card) takes the newest model's levels instead of no
// effort at all. The chat-latest keys map to an empty list, so they still
// send nothing.
func levelsFor(name string) []string {
	best := ""
	found := false
	for key := range effortLevels {
		if strings.HasPrefix(name, key) && len(key) > len(best) {
			best, found = key, true
		}
	}
	if found {
		return effortLevels[best]
	}
	return effortLevels["gpt-6.3-astra"]
}

func (p protocol) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	levels := levelsFor(m.Name)
	effort := ""
	if m.Thinking == "off" {
		// Effort "none" is not a thinking switch on every model, and some
		// cannot turn thinking off at all. Ask for the cheapest level the
		// model accepts instead, or nothing when it takes no effort.
		if len(levels) > 0 {
			effort = levels[0]
		}
	} else if m.Effort != "" {
		effort = nearestEffort(levels, m.Effort)
	}
	// The base sends m.Effort verbatim as reasoning.effort. Pass the mapped
	// level in its place so member order stays the base's own.
	mm := m
	mm.Effort = effort
	return p.Responses.Build(mm, r)
}

// nearestEffort picks the accepted level closest to the requested one on
// the engine's ladder; ties go to the higher level so thinking stays on.
// "none" is not a candidate for a requested effort, only for Thinking off.
func nearestEffort(levels []string, effort string) string {
	want := -1
	for i, e := range efforts {
		if e == effort {
			want = i
			break
		}
	}
	if want < 0 {
		return ""
	}
	best, bestIdx, bestDist := "", -1, len(efforts)+1
	for _, level := range levels {
		if level == "none" {
			continue
		}
		idx := -1
		for i, e := range efforts {
			if e == level {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		dist := idx - want
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist || (dist == bestDist && idx > bestIdx) {
			best, bestIdx, bestDist = level, idx, dist
		}
	}
	return best
}
