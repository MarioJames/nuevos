// Package sandbox runs commands and works with files in an isolated
// Onlyboxes sandbox, one session per run. It has no tables and no API of
// its own, only the sandbox toolset.
package sandbox

import (
	"context"
	"fmt"
	"strings"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/sandbox/internal/tools"
	"github.com/MarioJames/nuevos/platform/config"
)

func Open(ctx context.Context, d module.Deps) (module.Parts, error) {
	var cfg struct {
		URL       string `json:"url"`
		KeySecret string `json:"key_secret"`
	}
	if err := config.Read(d.Config, &cfg); err != nil {
		return module.Parts{}, err
	}
	if err := config.HTTPURL(cfg.URL); err != nil {
		return module.Parts{}, err
	}
	key, err := config.Secret(ctx, d.Secrets, cfg.KeySecret)
	if err != nil {
		return module.Parts{}, fmt.Errorf("sandbox: %w", err)
	}
	client := &tools.Client{BaseURL: strings.TrimSuffix(cfg.URL, "/"), Key: key}
	return module.Parts{Tools: &tools.Toolset{Client: client, Offers: d.Offers}}, nil
}
