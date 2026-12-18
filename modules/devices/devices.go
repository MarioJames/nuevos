// Package devices pairs a person's own computer with Nuevos and lets runs
// work on it: files and commands there, through the nuevos-device client.
package devices

import (
	"context"
	"time"

	"github.com/MarioJames/nuevos/module"
	devicesvc "github.com/MarioJames/nuevos/modules/devices/internal/devices"
	"github.com/MarioJames/nuevos/modules/devices/internal/store"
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
	s := &devicesvc.Service{DB: d.DB, URL: d.URL, Signal: d.Signal}
	s.Routes(d.API)
	s.RoutesLink(d.API)
	d.Offers.Add(s)
	// The listener for new calls runs with this build and ends with it.
	listen, stop := context.WithCancel(context.Background())
	if err := s.StartHub(listen); err != nil {
		stop()
		return module.Parts{}, err
	}
	return module.Parts{
		Tools: s,
		Work: map[string]module.Work{
			"expire": {Run: s.Expire, Every: 30 * time.Second},
		},
		Close: stop,
	}, nil
}
