// Package glm knows the models of GLM (Zhipu) and where its API differs
// from the OpenAI chat format.
package glm

import (
	_ "embed"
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
	llm.Register("glm", protocol{Chat: llm.Chat{Reasoning: true}})
	llm.RegisterCards(cards)
}

// protocol speaks Zhipu's chat completions format. Thinking arrives as
// reasoning_content and is sent back on the assistant message, which the
// embedded format already handles. The request differs in the output cap,
// the thinking switch and its effort levels, and tool streaming.
type protocol struct {
	llm.Chat
}

var _ llm.Protocol = protocol{}

// Check refuses a thinking value that GLM has no switch for. Thinking
// "off" is honoured on every model by Build, either as disabled or, on
// models that always think, as their cheapest level.
func (protocol) Check(m llm.Model) error {
	switch m.Thinking {
	case "", "adaptive", "off":
		return nil
	default:
		return fmt.Errorf("thinking %q is not a setting of this protocol", m.Thinking)
	}
}

// version reads glm-<major>[.<minor>] at the start of a model id. A suffix
// such as -flash or -turbo keeps the mainline text contract; vision ids
// such as glm-5v-turbo or glm-4.6v do not parse and get no mainline features.
func version(name string) (major, minor int, hasMinor, ok bool) {
	s, found := strings.CutPrefix(strings.ToLower(strings.TrimSpace(name)), "glm-")
	if !found || s == "" {
		return 0, 0, false, false
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, 0, false, false
	}
	major, err := strconv.Atoi(s[:i])
	if err != nil {
		return 0, 0, false, false
	}
	if i < len(s) && s[i] == '.' {
		j := i + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j == i+1 {
			return 0, 0, false, false
		}
		minor, err = strconv.Atoi(s[i+1 : j])
		if err != nil {
			return 0, 0, false, false
		}
		i, hasMinor = j, true
	}
	if i < len(s) && s[i] != '-' {
		return 0, 0, false, false
	}
	return major, minor, hasMinor, true
}

// alwaysOn reports whether thinking cannot be disabled. GLM-5.3 and later,
// including the Flash variants, always think; earlier models take a per-turn
// switch.
func alwaysOn(name string) bool {
	major, minor, hasMinor, ok := version(name)
	if !ok {
		return false
	}
	return major > 5 || (major == 5 && hasMinor && minor >= 3)
}

type effortKind int

const (
	effortNone effortKind = iota
	effortHighMax
	effortLowHighMax
)

// effortLevels names the effort levels a model accepts, from LobeHub's
// model list: GLM-5.3 and later take low, high and max; GLM-5.2 takes high
// and max; earlier models and -turbo variants take no effort setting.
func effortLevels(name string) effortKind {
	major, minor, hasMinor, ok := version(name)
	if !ok {
		return effortNone
	}
	switch {
	case major > 5 || (major == 5 && hasMinor && minor >= 3):
		return effortLowHighMax
	case major == 5 && hasMinor && minor == 2:
		return effortHighMax
	default:
		return effortNone
	}
}

// mappedEffort sends the nearest level the model accepts. Unknown values
// and models without an effort setting send nothing, never a rejected value.
func mappedEffort(name, effort string) string {
	if effort == "" {
		return ""
	}
	switch effortLevels(name) {
	case effortLowHighMax:
		switch effort {
		case "minimal", "low":
			return "low"
		case "medium", "high":
			return "high"
		case "xhigh", "max":
			return "max"
		}
	case effortHighMax:
		// GLM-5.2 maps low and medium to high and xhigh to max itself.
		// Send those two effective levels so thinking stays on.
		switch effort {
		case "minimal", "low", "medium", "high":
			return "high"
		case "xhigh", "max":
			return "max"
		}
	}
	return ""
}

// supportsToolStream reports whether the model takes tool_stream, which
// streams tool call arguments as they are generated. Zhipu documents it for
// GLM-4.6 and later, including the Flash and Turbo variants.
func supportsToolStream(name string) bool {
	major, minor, hasMinor, ok := version(name)
	if !ok {
		return false
	}
	return major >= 5 || (major == 4 && hasMinor && minor >= 6)
}

func (p protocol) Build(m llm.Model, r llm.Request) llm.HTTPRequest {
	// The base would send Effort raw and the cap as max_completion_tokens.
	// GLM takes mapped levels and max_tokens instead, added below.
	base := m
	base.Effort = ""
	cap := r.MaxOutputTokens
	baseR := r
	baseR.MaxOutputTokens = 0

	effort := mappedEffort(m.Name, m.Effort)
	thinkingType := ""
	preserve := false
	switch m.Thinking {
	case "adaptive":
		thinkingType = "enabled"
		preserve = true
	case "off":
		if alwaysOn(m.Name) {
			// Thinking cannot be disabled; the cheapest accepted request is
			// enabled at low effort.
			thinkingType = "enabled"
			effort = "low"
		} else {
			thinkingType = "disabled"
			effort = ""
		}
	}

	req := p.Chat.Build(base, baseR)
	if thinkingType != "" {
		if preserve {
			// Older models drop historical reasoning_content by default;
			// keep it so interleaved thinking survives tool calls.
			req.Add(llm.Field("thinking", map[string]any{"type": thinkingType, "clear_thinking": false}))
		} else {
			req.Add(llm.Field("thinking", map[string]string{"type": thinkingType}))
		}
	}
	if effort != "" {
		req.Add(llm.Field("reasoning_effort", effort))
	}
	if supportsToolStream(m.Name) && r.Tools != nil {
		req.Add(llm.Field("tool_stream", true))
	}
	if cap > 0 {
		req.Add(llm.Field("max_tokens", cap))
	}
	return req
}
