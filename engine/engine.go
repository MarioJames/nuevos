// Package engine runs agents: it calls models, executes tools and stores every
// step. Its namespace is "runs". It knows modules only through package module.
package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/engine/internal/api"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/settings"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/postgres"
	"github.com/MarioJames/nuevos/server"
)

const Name = "runs"

// drainTimeout fits into the 30 seconds that Docker and Kubernetes usually
// allow. Runs that need longer continue on another instance.
const drainTimeout = 20 * time.Second

// Peers is how the instances of one deployment reach each other. The key is the
// service key, which is the same everywhere. URL is the address of this instance.
type Peers struct{ URL, Key string }

func Open(ctx context.Context, db *pgxpool.Pool, who *server.Server, config json.RawMessage, secrets module.Secrets, toolsets map[string]module.Toolset, offers *module.Offers, publish module.Publish, peers Peers) (http.Handler, func(), error) {
	cfg, err := settings.Load(ctx, config, secrets)
	if err != nil {
		return nil, nil, err
	}
	if err := postgres.Migrate(ctx, db, Name, store.Migrations()); err != nil {
		return nil, nil, err
	}
	st := store.New(db)
	st.Publish = func(ctx context.Context, tx pgx.Tx, tenant string, s module.RunStatus) error {
		return publish(ctx, tx, module.EngineFacts[0], tenant, s)
	}
	e := run.NewEngine(st, run.Options{Models: cfg.Models, Default: cfg.Default, Toolsets: toolsets, Rights: who.Rights, URL: peers.URL})
	handler := api.New(st, e, who, offers, peers.Key)
	who.Permissions = append(who.Permissions, Name+":read", Name+":write")
	return handler, func() {
		ctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
		defer cancel()
		e.Close(ctx)
	}, nil
}
