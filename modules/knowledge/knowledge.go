// Package knowledge manages uploaded documents and lets agents search them.
// This file only puts the parts together. Everything else is in internal.
package knowledge

import (
	"context"
	"fmt"
	"time"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/embed"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/files"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/index"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/store"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/tools"
	"github.com/MarioJames/nuevos/platform/config"
)

func Open(ctx context.Context, d module.Deps) (module.Parts, error) {
	var cfg struct {
		Embedding struct {
			BaseURL      string `json:"base_url"`
			APIKeySecret string `json:"api_key_secret"`
			Model        string `json:"model"`
		} `json:"embedding"`
	}
	if err := config.Read(d.Config, &cfg); err != nil {
		return module.Parts{}, err
	}
	key, err := config.Secret(ctx, d.Secrets, cfg.Embedding.APIKeySecret)
	if err != nil {
		return module.Parts{}, fmt.Errorf("embedding: %w", err)
	}
	if err := config.HTTPURL(cfg.Embedding.BaseURL); err != nil {
		return module.Parts{}, err
	}
	client := &embed.Client{BaseURL: cfg.Embedding.BaseURL, APIKey: key, Model: cfg.Embedding.Model}
	if err := d.Migrate(ctx, store.Migrations); err != nil {
		return module.Parts{}, err
	}
	f := &files.Service{DB: d.DB, Embed: client, Enqueue: d.Enqueue, Signal: d.Signal}
	f.Routes(d.API)
	return module.Parts{
		Close: f.Close,
		Tools: &tools.Toolset{Index: index.New(d.DB), Embed: client},
		Work: map[string]module.Work{
			"embed": {Run: f.Process, GaveUp: f.GaveUp, Timeout: 8 * time.Minute, Attempts: 5},
		},
	}, nil
}
