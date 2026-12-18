// Package host gives modules everything in module.Deps and takes what they plug
// in. The program and the tests of a module use the same code.
package host

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/postgres"
	"github.com/MarioJames/nuevos/platform/queue"
	"github.com/MarioJames/nuevos/platform/secrets"
	"github.com/MarioJames/nuevos/platform/settings"
	"github.com/MarioJames/nuevos/platform/signals"
	"github.com/MarioJames/nuevos/server"
)

type Host struct {
	DB      *pgxpool.Pool
	Server  *server.Server
	Queue   *queue.Queue
	Signals *signals.Hub
	Names   []string // open modules
	Tools   map[string]module.Toolset
	Offers  *module.Offers
	// Networks may be reached although they are not public; set it before Open.
	Networks []netip.Prefix
	// URL is the address under which people reach this deployment; set it before Open.
	URL   string
	vault *secrets.Vault
	close []func()
}

func New(ctx context.Context, databaseURL string, auth ...server.Authenticator) (*Host, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(queue.Migrate(ctx, pool), settings.Migrate(ctx, pool)); err != nil {
		pool.Close()
		return nil, err
	}
	vault, err := secrets.Open(ctx, pool, os.Getenv("NUEVOS_SECRET_KEYS"))
	if err != nil {
		pool.Close()
		return nil, err
	}
	return &Host{vault: vault, DB: pool, Server: server.New("nuevos", auth...), Queue: queue.New(pool), Signals: signals.New(pool), Names: []string{}, Tools: map[string]module.Toolset{}, Offers: &module.Offers{}}, nil
}

// Secrets are those of a section that is not a module, such as "runs".
func (h *Host) Secrets(section string) module.Secrets { return h.vault.For(section) }

func (h *Host) Open(ctx context.Context, m module.Definition, config []byte) error {
	p, err := m.Open(ctx, module.Deps{DB: h.DB, API: h.Server.Group(m.Name), Config: config, Offers: h.Offers, Secrets: h.vault.For(m.Name), Networks: h.Networks, URL: h.URL,
		Migrate: func(ctx context.Context, files fs.FS) error { return postgres.Migrate(ctx, h.DB, m.Name, files) },
		// A module publishes under its own name and only what it declared.
		Publish: func(ctx context.Context, tx pgx.Tx, topic, tenant string, data any) error {
			if !slices.Contains(m.Publishes, topic) {
				return fmt.Errorf("module %s does not declare the fact %q in module.json", m.Name, topic)
			}
			return h.Queue.Publish(ctx, tx, m.Name+"."+topic, tenant, data)
		},
		Enqueue: func(ctx context.Context, tx pgx.Tx, name, tenant string, data any) error {
			return h.Queue.Add(ctx, tx, m.Name, name, tenant, data)
		},
		Signal: func(ctx context.Context, tx pgx.Tx, tenant, subject string) error {
			return signals.Send(ctx, tx, tenant, subject, m.Name)
		},
	})
	if err != nil {
		return fmt.Errorf("module %s: %w", m.Name, err)
	}
	if p.Close != nil {
		h.close = append(h.close, p.Close)
	}
	// A dot marks a fact of another module. Those must match the manifest.
	facts := slices.DeleteFunc(slices.Sorted(maps.Keys(p.Work)), func(n string) bool { return !strings.Contains(n, ".") })
	if want := slices.Sorted(slices.Values(m.Receives)); !slices.Equal(facts, want) {
		return fmt.Errorf("module %s: module.json receives %v, the code handles %v", m.Name, want, facts)
	}
	if err := h.Queue.Register(m.Name, p.Work); err != nil {
		return err
	}
	if p.Tools != nil {
		h.Tools[m.Name] = p.Tools
	}
	h.Names = append(h.Names, m.Name)
	return nil
}

// Start runs the background work when work is set, and opens the API.
func (h *Host) Start(ctx context.Context, work bool) (http.Handler, error) {
	if err := h.Queue.Start(ctx, work); err != nil {
		return nil, err
	}
	h.Server.Access, _ = module.Find[server.Access](h.Offers)
	h.Server.SignIn, _ = module.Find[server.SignIn](h.Offers)
	h.Server.Apps, _ = module.Find[server.Apps](h.Offers)
	h.Server.Tokens, _ = module.Find[server.Tokens](h.Offers)
	h.Server.Me(h.Names)
	h.Server.Mux().Handle("GET /v1/system/events", h.Signals.Handler(h.Server.Who))
	// Close ends the streams of this build, so that pages connect to the next one.
	listen, stop := context.WithCancel(ctx)
	h.close = append(h.close, stop)
	go h.Signals.Run(listen)
	return h.Server.Handler(), nil
}

// Close lets running work finish for up to 20 seconds: Docker and Kubernetes
// usually allow 30.
func (h *Host) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	h.Queue.Stop(ctx)
	for _, c := range slices.Backward(h.close) {
		c()
	}
	h.DB.Close()
}
