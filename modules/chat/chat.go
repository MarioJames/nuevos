// Package chat keeps conversations and their versions, for the person who started them.
package chat

import (
	"context"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/chat/internal/conversations"
	"github.com/MarioJames/nuevos/modules/chat/internal/store"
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
	s := &conversations.Service{DB: d.DB, Offers: d.Offers, Enqueue: d.Enqueue, Signal: d.Signal}
	s.Routes(d.API)
	return module.Parts{Work: map[string]module.Work{
		"runs.status": {Run: s.Status},
		"title":       {Run: s.GenerateTitle},
	}}, nil
}
