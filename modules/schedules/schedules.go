// Package schedules starts agents at set times, for the person who set them.
package schedules

import (
	"context"
	"time"
	_ "time/tzdata"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/schedules/internal/store"
	"github.com/MarioJames/nuevos/modules/schedules/internal/tasks"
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
	s := &tasks.Service{DB: d.DB, Enqueue: d.Enqueue, Offers: d.Offers}
	s.Routes(d.API)
	return module.Parts{Work: map[string]module.Work{
		"plan":        {Run: s.Plan, Every: 10 * time.Second},
		"start":       {Run: s.StartTask, GaveUp: s.StartGaveUp, Attempts: 5},
		"runs.status": {Run: s.Status},
	}}, nil
}
