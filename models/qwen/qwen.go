// Package qwen knows the models of Qwen (Alibaba Cloud Model Studio) and where its API differs
// from the OpenAI chat format.
package qwen

import (
	_ "embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/MarioJames/nuevos/platform/llm"
)

// models.json is written by scripts/model-cards.ts; see docs/models.md.
//
//go:embed models.json
var cards []byte

type modelKind uint8

const (
	// kindHybrid toggles thinking with enable_thinking only.
	kindHybrid modelKind = iota
	// kindNoThinking sends no thinking or effort fields (pre-3.8 omni models).
	kindNoThinking
	// kindThinkingOnly keeps enable_thinking true (dedicated *-thinking models).
	kindThinkingOnly
	// kindEffort38 is hybrid and accepts reasoning_effort low, medium, xhigh.
	kindEffort38
	// kindEffort4 is hybrid and accepts reasoning_effort low, high, xhigh.
	kindEffort4
)

// versionedID matches commercial, open-weight, and omni ids like qwen4-max,
// qwen3.8-max-0902, qwen3.5-27b, and qwen3.5-omni-plus.
var versionedID = regexp.MustCompile(`^qwen(\d+)(?:\.(\d+))?-([a-z0-9]+)`)

type protocol struct{ llm.Chat }

func init() {
	llm.Register("qwen", protocol{llm.Chat{Reasoning: true}})
	llm.RegisterCards(cards)
}

func (protocol) Check(m llm.Model) error {
	switch m.Thinking {
	case "", "adaptive", "off":
		return nil
	default:
		return fmt.Errorf("thinking %q is not a setting of this protocol", m.Thinking)
	}
}

func (p protocol) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	kind := classify(m.Name)
	thinking := m.Thinking
	effort := m.Effort

	// Clear Effort so the base Chat.Build never emits an unmapped reasoning_effort.
	m.Effort = ""
	req := p.Chat.Build(m, r)

	// Member order stays fixed from call to call for prompt caching.
	switch kind {
	case kindNoThinking:
		return req
	case kindThinkingOnly:
		req.Add(llm.Field("enable_thinking", true))
		return req
	default:
		if thinking == "off" {
			// Omit reasoning_effort when thinking is disabled so fields never conflict.
			req.Add(llm.Field("enable_thinking", false))
			return req
		}
		if thinking == "adaptive" {
			req.Add(llm.Field("enable_thinking", true))
		}
		if mapped := mapEffort(kind, effort); mapped != "" {
			req.Add(llm.Field("reasoning_effort", mapped))
		}
		return req
	}
}

func classify(name string) modelKind {
	id := strings.ToLower(strings.TrimSpace(name))
	if strings.Contains(id, "-thinking") {
		return kindThinkingOnly
	}
	if strings.HasPrefix(id, "qwen-omni") {
		return kindNoThinking
	}
	m := versionedID.FindStringSubmatch(id)
	if m == nil {
		return kindHybrid
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return kindHybrid
	}
	minor := 0
	if m[2] != "" {
		minor, err = strconv.Atoi(m[2])
		if err != nil {
			return kindHybrid
		}
	}
	if m[3] == "omni" && !atLeast(major, minor, 3, 8) {
		return kindNoThinking
	}
	if atLeast(major, minor, 4, 0) {
		return kindEffort4
	}
	if atLeast(major, minor, 3, 8) {
		return kindEffort38
	}
	return kindHybrid
}

func atLeast(major, minor, wantMajor, wantMinor int) bool {
	return major > wantMajor || (major == wantMajor && minor >= wantMinor)
}

func mapEffort(kind modelKind, effort string) string {
	switch kind {
	case kindEffort38:
		switch effort {
		case "minimal", "low":
			return "low"
		case "medium":
			return "medium"
		case "high", "xhigh", "max":
			return "xhigh"
		}
	case kindEffort4:
		switch effort {
		case "minimal", "low":
			return "low"
		case "medium", "high":
			return "high"
		case "xhigh", "max":
			return "xhigh"
		}
	}
	return ""
}
