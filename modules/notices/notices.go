// Package notices tells people about things that happened without them.
package notices

import (
	"context"
	"time"

	"github.com/MarioJames/nuevos/module"
	noticesvc "github.com/MarioJames/nuevos/modules/notices/internal/notices"
	"github.com/MarioJames/nuevos/modules/notices/internal/store"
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
	s := &noticesvc.Service{DB: d.DB, Signal: d.Signal}
	s.Routes(d.API)
	d.Offers.Add(s)
	return module.Parts{Work: map[string]module.Work{
		"cleanup": {Run: s.Cleanup, Every: 24 * time.Hour},
	}}, nil
}
