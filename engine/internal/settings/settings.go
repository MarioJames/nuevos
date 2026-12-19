// Package settings reads the section "runs" of the configuration.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/MarioJames/nuevos/platform/llm"
	// The wire formats register themselves; providers are compiled in by the program.
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/config"
	_ "github.com/MarioJames/nuevos/platform/llm/anthropic"
	_ "github.com/MarioJames/nuevos/platform/llm/responses"
)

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
			Images          *bool  `json:"images"`
			Effort          string `json:"effort"`
			Thinking        string `json:"thinking"`
			MaxConcurrent   int    `json:"max_concurrent"`
			// Extra members for the body of every request to this model.
			Extra map[string]json.RawMessage `json:"extra"`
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
		if m.Model == "" {
			m.Model = name
		}
		// What the settings leave out comes from the card of the model.
		card, known := llm.CardOf(m.Model)
		if m.Protocol == "" {
			if m.Protocol = card.Protocol; !known {
				m.Protocol = "openai-chat"
			}
		}
		if m.BaseURL == "" {
			if m.BaseURL = card.BaseURL; !known {
				check(where, fmt.Errorf("there is no model card for %q, so base_url is required", m.Model))
			}
		}
		if m.ContextWindow == 0 {
			m.ContextWindow = card.ContextWindow
		}
		if m.MaxOutputTokens == 0 {
			m.MaxOutputTokens = card.MaxOutputTokens
		}
		if m.Images == nil {
			m.Images = &card.Images
		}
		if m.Effort == "" {
			m.Effort = card.Effort
		}
		if m.Thinking == "" {
			m.Thinking = card.Thinking
		}
		protocol, ok := llm.Named(m.Protocol)
		if !ok {
			check(where, fmt.Errorf("unknown protocol %q; there are %s", m.Protocol, strings.Join(llm.Protocols(), ", ")))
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
		if m.Effort != "" && !slices.Contains(llm.Efforts, m.Effort) {
			check(where, fmt.Errorf("unknown effort %q", m.Effort))
		}
		switch m.Thinking {
		case "", "adaptive", "off":
		default:
			check(where, fmt.Errorf("unknown thinking %q", m.Thinking))
		}
		key, err := config.Secret(ctx, secrets, m.APIKeySecret)
		check(where, err)
		if m.BaseURL != "" {
			check(where, config.HTTPURL(m.BaseURL))
		}
		model := llm.Model{
			Protocol: protocol, BaseURL: m.BaseURL, APIKey: key, Name: m.Model,
			ContextWindow: m.ContextWindow, CompactAt: m.CompactAt, MaxOutputTokens: m.MaxOutputTokens, Images: *m.Images,
			Effort: m.Effort, Thinking: m.Thinking, MaxConcurrent: m.MaxConcurrent,
		}
		if !ok {
			continue
		}
		check(where, protocol.Check(model))
		if len(m.Extra) > 0 {
			taken, err := llm.BodyKeys(model)
			check(where, err)
			for _, k := range slices.Sorted(maps.Keys(m.Extra)) {
				if slices.Contains(taken, k) {
					check(where, fmt.Errorf("extra: %q is written by the protocol itself", k))
				}
			}
			model.Extra = llm.ExtraMembers(m.Extra)
		}
		out.Models[name] = model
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
