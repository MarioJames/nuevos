// Package usage counts the tokens that runs use and shows them per workspace.
package usage

import (
	"context"
	"time"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/usage/internal/store"
	"github.com/MarioJames/nuevos/modules/usage/internal/usage"
	"github.com/MarioJames/nuevos/platform/config"
)

func Open(ctx context.Context, d module.Deps) (module.Parts, error) {
	var cfg struct{}
	if err := config.Read(d.Config, &cfg); err != nil {
		return module.Parts{}, err
	}
	if err := d.Migrate(ctx, store.Migrations); err != nil {
		return module.Parts{}, err
	}
	s := &usage.Service{DB: d.DB}
	s.Routes(d.API)
	return module.Parts{Work: map[string]module.Work{
		"runs.status": {Run: s.Status},
		"runs.usage":  {Run: s.ModelUsage},
		"cleanup":     {Run: s.Cleanup, Every: 24 * time.Hour},
	}}, nil
}
