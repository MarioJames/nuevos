package people

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/modules/access/internal/store"
	"github.com/MarioJames/nuevos/platform/postgres"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

func TestFirstSignIn(t *testing.T) {
	ctx := context.Background()
	db, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := postgres.Migrate(ctx, db, "access", store.Migrations); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db}
	var all sync.WaitGroup
	ids := make([]server.Identity, 8)
	for i := range ids { // eight tabs at once
		all.Go(func() {
			var err error
			if ids[i], err = s.SignIn(ctx, Person{"https://id.example.com", "42", "Ann", "ann@example.com"}); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	for _, id := range ids {
		if id.Tenant == "" || id.Tenant != ids[0].Tenant || id.Subject != ids[0].Subject {
			t.Fatal("one person got two workspaces", ids)
		}
	}
	// The same number at another sign-in service is another person.
	other, err := s.SignIn(ctx, Person{"https://other.example.com", "42", "Ann", "ann@example.com"})
	if err != nil || other.Subject == ids[0].Subject || other.Tenant == ids[0].Tenant {
		t.Fatal(other, err)
	}
	g, err := s.Grants(ctx, ids[0].Tenant, ids[0].Subject)
	if err != nil || g.Can("anything:manage") != server.All {
		t.Fatal(g, err)
	}
	if _, err := s.Grants(ctx, ids[0].Tenant, other.Subject); !errors.As(err, new(*server.Error)) {
		t.Fatal(err)
	}
}
