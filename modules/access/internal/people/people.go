// Package people knows who belongs to which workspace and what they may do.
package people

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// roles name no module, so they fit every module that is added later. Owner is
// the only one so far: everybody owns the workspace they got when they signed up.
var roles = map[string]server.Grants{
	"owner": {"*:read": server.All, "*:write": server.All, "*:manage": server.All},
}

type Service struct{ DB *pgxpool.Pool }

// Grants implements server.Access. It runs on every request and is not cached,
// so a change counts at once.
func (s *Service) Grants(ctx context.Context, tenant, subject string) (server.Grants, error) {
	var role string
	err := s.DB.QueryRow(ctx, `SELECT role FROM access.members WHERE tenant = $1 AND subject = $2`, tenant, subject).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, server.Fail(403, "not_a_member", "not a member of this workspace")
	}
	if err != nil {
		return nil, err
	}
	g, ok := roles[role]
	if !ok {
		return nil, fmt.Errorf("member %s has the unknown role %q", subject, role)
	}
	return g, nil
}

// Name implements server.Access.
func (s *Service) Name(ctx context.Context, subject string) (name string, err error) {
	err = s.DB.QueryRow(ctx, `SELECT name FROM access.users WHERE id = $1`, subject).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) { // a backend may name people that never signed in
		return "", nil
	}
	return name, err
}

// Person implements module.People.
func (s *Service) Person(ctx context.Context, subject string) (p module.Person, err error) {
	err = s.DB.QueryRow(ctx, `SELECT name, email, issuer, external_id FROM access.users WHERE id = $1`, subject).Scan(&p.Name, &p.Email, &p.Issuer, &p.ExternalID)
	if errors.Is(err, pgx.ErrNoRows) { // a backend may name people that never signed in
		return module.Person{}, nil
	}
	return p, err
}

// Person is somebody as the sign-in service describes them.
type Person struct{ Issuer, ExternalID, Name, Email string }

// Profile is the person as the workspace shows them.
type Profile struct {
	Name      string `json:"name"`
	Email     string `json:"email"`
	Workspace string `json:"workspace"`
}

// Profile finds the person in this workspace.
func (s *Service) Profile(ctx context.Context, tenant, subject string) (Profile, error) {
	if subject == "" {
		return Profile{}, server.NotFound("person")
	}
	var p Profile
	err := s.DB.QueryRow(ctx, `SELECT u.name, u.email, w.name FROM access.users u
		JOIN access.members m ON m.subject = u.id JOIN access.workspaces w ON w.id = m.tenant
		WHERE u.id = $1 AND m.tenant = $2`, subject, tenant).Scan(&p.Name, &p.Email, &p.Workspace)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, server.NotFound("person")
	}
	return p, err
}

// SignIn finds or creates the person. The first time they also get a workspace
// of their own. It returns the workspace they joined first.
func (s *Service) SignIn(ctx context.Context, p Person) (id server.Identity, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// The update locks the row, so a second sign-in at the same moment waits
		// here and then finds the workspace.
		if err := tx.QueryRow(ctx, `INSERT INTO access.users (id, issuer, external_id, name, email) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (issuer, external_id) DO UPDATE SET name = EXCLUDED.name, email = EXCLUDED.email RETURNING id`,
			newID("u"), p.Issuer, p.ExternalID, p.Name, p.Email).Scan(&id.Subject); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT tenant FROM access.members WHERE subject = $1 ORDER BY created_at, tenant LIMIT 1`, id.Subject).Scan(&id.Tenant)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		id.Tenant = newID("w")
		_, err = tx.Exec(ctx, `WITH w AS (INSERT INTO access.workspaces (id, name) VALUES ($1, $2) RETURNING id)
			INSERT INTO access.members (tenant, subject, role) SELECT id, $3, 'owner' FROM w`, id.Tenant, p.Name, id.Subject)
		return err
	})
	return id, err
}

func newID(kind string) string { return kind + "_" + strings.ToLower(rand.Text()) }
