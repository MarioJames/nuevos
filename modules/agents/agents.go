// Package agents keeps the agents that people set up for their conversations.
package agents

import (
	"context"

	"github.com/MarioJames/nuevos/module"
	agentsvc "github.com/MarioJames/nuevos/modules/agents/internal/agents"
	"github.com/MarioJames/nuevos/modules/agents/internal/store"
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
	s := &agentsvc.Service{DB: d.DB, Offers: d.Offers}
	s.Routes(d.API)
	if d.Offers != nil {
		d.Offers.Add(s)
	}
	return module.Parts{}, nil
}
