// Package settings reads the section "runs" of the configuration.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
	"github.com/MarioJames/nuevos/engine/internal/llm/responses"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/config"
)

var protocols = map[string]llm.Protocol{
	"":                 llm.Chat{},
	"openai-chat":      llm.Chat{},
	"openai-responses": responses.Responses{},
	"anthropic":        anthropic.Messages{},
}

// Runtime is the section "runs" with every reference resolved.
type Runtime struct {
	Models    map[string]llm.Model
	Default   string // the model of a run that names none
	Small     string // the model for short requests and history summaries; "" means the default model
	GoalCheck string // default completion guard mode: "", "auto", "always" or "off"
}

func Load(ctx context.Context, section json.RawMessage, secrets module.Secrets) (Runtime, error) {
	var file struct {
		DefaultModel string `json:"default_model"`
		SmallModel   string `json:"small_model"`
		GoalCheck    string `json:"goal_check"`
		Models       map[string]struct {
			Protocol        string `json:"protocol"`
			BaseURL         string `json:"base_url"`
			APIKeySecret    string `json:"api_key_secret"`
			Model           string `json:"model"`
			ContextWindow   int64  `json:"context_window"`
			CompactAt       int64  `json:"compact_at"`
			MaxOutputTokens int64  `json:"max_output_tokens"`
			Images          bool   `json:"images"`
			Effort          string `json:"effort"`
			Thinking        string `json:"thinking"`
			MaxConcurrent   int    `json:"max_concurrent"`
		} `json:"models"`
	}
	if err := config.Read(section, &file); err != nil {
		return Runtime{}, err
	}
	var errs []error
	check := func(where string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", where, err))
		}
	}
	out := Runtime{Models: map[string]llm.Model{}}
	if len(file.Models) == 0 {
		check("models", errors.New("at least one model is required"))
	}
	for name, m := range file.Models {
		where := fmt.Sprintf("model %q", name)
		protocol, ok := protocols[m.Protocol]
		if !ok {
			check(where, fmt.Errorf("unknown protocol %q", m.Protocol))
		}
		if m.ContextWindow < 0 || m.MaxOutputTokens < 0 {
			check(where, errors.New("context_window and max_output_tokens must not be negative"))
		}
		if m.CompactAt < 0 {
			check(where, errors.New("compact_at must not be negative"))
		} else if m.CompactAt > 0 && m.ContextWindow == 0 {
			check(where, errors.New("compact_at needs a context_window"))
		} else if m.CompactAt >= m.ContextWindow && m.CompactAt > 0 {
			check(where, errors.New("compact_at must be smaller than context_window"))
		}
		if m.MaxConcurrent < 0 {
			check(where, errors.New("max_concurrent must not be negative"))
		}
		switch m.Effort {
		case "", "minimal", "low", "medium", "high", "xhigh", "max":
		default:
			check(where, fmt.Errorf("unknown effort %q", m.Effort))
		}
		switch m.Thinking {
		case "", "adaptive", "off":
		default:
			check(where, fmt.Errorf("unknown thinking %q", m.Thinking))
		}
		if m.Thinking != "" && m.Protocol != "anthropic" {
			check(where, errors.New("thinking is only for the anthropic protocol"))
		}
		key, err := config.Secret(ctx, secrets, m.APIKeySecret)
		check(where, err)
		check(where, config.HTTPURL(m.BaseURL))
		if m.Model == "" {
			m.Model = name
		}
		out.Models[name] = llm.Model{
			Protocol: protocol, BaseURL: m.BaseURL, APIKey: key, Name: m.Model,
			ContextWindow: m.ContextWindow, CompactAt: m.CompactAt, MaxOutputTokens: m.MaxOutputTokens, Images: m.Images,
			Effort: m.Effort, Thinking: m.Thinking, MaxConcurrent: m.MaxConcurrent,
		}
	}
	if out.Default = file.DefaultModel; out.Default == "" && len(out.Models) > 0 {
		out.Default = slices.Min(slices.Collect(maps.Keys(out.Models)))
	} else if _, ok := out.Models[out.Default]; !ok {
		check("default_model", fmt.Errorf("there is no model %q", out.Default))
	}
	if out.Small = file.SmallModel; out.Small != "" {
		if _, ok := out.Models[out.Small]; !ok {
			check("small_model", fmt.Errorf("there is no model %q", out.Small))
		}
	}
	out.GoalCheck = file.GoalCheck
	switch out.GoalCheck {
	case "", "auto", "always", "off":
	default:
		check("goal_check", fmt.Errorf("unknown goal_check %q", out.GoalCheck))
	}
	return out, errors.Join(errs...)
}
