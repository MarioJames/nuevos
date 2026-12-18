// Package web lets agents search the web and read its pages.
package web

import (
	"context"
	"errors"
	"fmt"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/web/internal/tools"
	"github.com/MarioJames/nuevos/platform/config"
)

func Open(ctx context.Context, d module.Deps) (module.Parts, error) {
	var cfg struct {
		Search struct {
			Provider     string `json:"provider"`
			BaseURL      string `json:"base_url"`
			APIKeySecret string `json:"api_key_secret"`
		} `json:"search"`
	}
	if err := config.Read(d.Config, &cfg); err != nil {
		return module.Parts{}, err
	}
	t := &tools.Toolset{Provider: cfg.Search.Provider, BaseURL: cfg.Search.BaseURL, Allow: d.Networks}
	switch cfg.Search.Provider {
	case "searxng":
		if cfg.Search.BaseURL == "" {
			return module.Parts{}, errors.New(`web: base_url is required for provider "searxng"`)
		}
		if err := config.HTTPURL(cfg.Search.BaseURL); err != nil {
			return module.Parts{}, fmt.Errorf("web: %w", err)
		}
	case "tavily":
		if cfg.Search.APIKeySecret == "" {
			return module.Parts{}, errors.New(`web: api_key_secret is required for provider "tavily"`)
		}
		key, err := config.Secret(ctx, d.Secrets, cfg.Search.APIKeySecret)
		if err != nil {
			return module.Parts{}, fmt.Errorf("web: %w", err)
		}
		t.APIKey = key
		if cfg.Search.BaseURL == "" {
			t.BaseURL = "https://api.tavily.com"
		} else if err := config.HTTPURL(cfg.Search.BaseURL); err != nil {
			return module.Parts{}, fmt.Errorf("web: %w", err)
		}
	default:
		return module.Parts{}, fmt.Errorf(`web: unknown search provider %q, expected "searxng" or "tavily"`, cfg.Search.Provider)
	}
	return module.Parts{Tools: t}, nil
}
