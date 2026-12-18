// Package access knows the people, their workspaces and what they may do there.
// Everything that checks a permission asks it through server.Access.
package access

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/access/internal/login"
	"github.com/MarioJames/nuevos/modules/access/internal/people"
	"github.com/MarioJames/nuevos/modules/access/internal/store"
	"github.com/MarioJames/nuevos/platform/config"
	"github.com/MarioJames/nuevos/server"
)

func Open(ctx context.Context, d module.Deps) (module.Parts, error) {
	var cfg struct {
		Company string   `json:"company"`
		Owners  []string `json:"owners"`
		Login   *struct {
			Issuer   string `json:"issuer"`
			ClientID string `json:"client_id"`
			Secret   string `json:"secret"` // names the stored client secret
			URL      string `json:"url"`
		} `json:"login"`
	}
	if err := config.Read(d.Config, &cfg); err != nil {
		return module.Parts{}, err
	}
	for _, owner := range cfg.Owners {
		owner = strings.TrimSpace(owner)
		addr, err := mail.ParseAddress(owner)
		if err != nil || addr.Address != owner {
			return module.Parts{}, fmt.Errorf("access owners: %q is not an e-mail address", owner)
		}
	}
	var browser *login.Service
	if cfg.Login != nil {
		if cfg.Login.ClientID == "" {
			return module.Parts{}, fmt.Errorf("access login: client_id is required")
		}
		secret, err := config.Secret(ctx, d.Secrets, cfg.Login.Secret)
		if err != nil {
			return module.Parts{}, fmt.Errorf("access login: %w", err)
		}
		if err := config.HTTPURL(cfg.Login.Issuer); err != nil {
			return module.Parts{}, err
		}
		if err := config.HTTPURL(cfg.Login.URL); err != nil {
			return module.Parts{}, err
		}
		browser = &login.Service{
			DB: d.DB, Issuer: cfg.Login.Issuer, ClientID: cfg.Login.ClientID,
			Secret: secret, URL: strings.TrimSuffix(cfg.Login.URL, "/"),
		}
	}
	if err := d.Migrate(ctx, store.Migrations); err != nil {
		return module.Parts{}, err
	}
	p := &people.Service{DB: d.DB, Company: strings.TrimSpace(cfg.Company), Owners: cfg.Owners}
	if err := p.SyncCompany(ctx); err != nil {
		return module.Parts{}, err
	}
	d.Offers.Add(p)
	server.Handle(d.API, "GET /me", "read", func(ctx context.Context, me *server.Caller, _ *struct{}) (people.Profile, error) {
		return p.Profile(ctx, me.Tenant, me.Subject)
	})
	parts := module.Parts{}
	if browser != nil {
		browser.People = p
		d.Offers.Add(browser)
		browser.Routes(d.API)
		parts.Work = map[string]module.Work{"sessions": {Every: time.Hour, Run: browser.Cleanup}}
	}
	return parts, nil
}
