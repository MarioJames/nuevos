// Package memory remembers facts and preferences about a person across conversations.
package memory

import (
	"context"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/memory/internal/memories"
	"github.com/MarioJames/nuevos/modules/memory/internal/store"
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
	s := &memories.Service{DB: d.DB}
	s.Routes(d.API)
	return module.Parts{Tools: s}, nil
}
