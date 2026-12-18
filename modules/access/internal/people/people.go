// Package people knows who belongs to the company and what they may do.
package people

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// The company an owner may do everything. A member may read everything,
// change only their own things, and see only their own usage.
var (
	ownerGrants  = server.Grants{"*:read": server.All, "*:write": server.All, "*:manage": server.All}
	memberGrants = server.Grants{"*:read": server.All, "*:write": server.Own, "usage:read": server.Own}
)

// DefaultCompany is the company name when the setting is empty.
const DefaultCompany = "公司"

type Service struct {
	DB *pgxpool.Pool
	// Company is the name shown for the one workspace of the deployment.
	Company string
	// Owners are the e-mail addresses of the company's owners, compared
	// without regard to case. A change counts at once: the settings reload
	// rebuilds this service.
	Owners []string
}

func (s *Service) companyName() string {
	if s.Company == "" {
		return DefaultCompany
	}
	return s.Company
}

func (s *Service) isOwner(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return false
	}
	for _, owner := range s.Owners {
		if strings.ToLower(strings.TrimSpace(owner)) == email {
			return true
		}
	}
	return false
}

func notAMember() error {
	return server.Fail(403, "not_a_member", "not a member of this workspace")
}

// company finds the one workspace of the deployment: the oldest one. It
// returns "" when there is none yet.
func companyID(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (string, error) {
	var id string
	err := db.QueryRow(ctx, `SELECT id FROM access.workspaces ORDER BY created_at, id LIMIT 1`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// SyncCompany keeps the name of the company workspace in step with the
// setting. The name comes from the settings only: a workspace kept from the
// time of personal workspaces is named after its person.
func (s *Service) SyncCompany(ctx context.Context) error {
	_, err := s.DB.Exec(ctx, `UPDATE access.workspaces SET name = $1
		WHERE id = (SELECT id FROM access.workspaces ORDER BY created_at, id LIMIT 1)`, s.companyName())
	return err
}

// Grants implements server.Access. It runs on every request and is not
// cached, so a change of owners counts at once. The stored role is kept for
// the record only; the rights come from the settings.
func (s *Service) Grants(ctx context.Context, tenant, subject string) (server.Grants, error) {
	company, err := companyID(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	if company == "" || tenant != company {
		return nil, notAMember()
	}
	var email string
	err = s.DB.QueryRow(ctx, `SELECT u.email FROM access.members m
		JOIN access.users u ON u.id = m.subject WHERE m.tenant = $1 AND m.subject = $2`, tenant, subject).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notAMember()
	}
	if err != nil {
		return nil, err
	}
	if s.isOwner(email) {
		return ownerGrants, nil
	}
	return memberGrants, nil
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

// Profile is the person as the account page shows them.
type Profile struct {
	Name    string `json:"name"`
	Email   string `json:"email"`
	Company string `json:"company"`
	Role    string `json:"role"` // owner or member
}

// Profile finds the person in this workspace.
func (s *Service) Profile(ctx context.Context, tenant, subject string) (Profile, error) {
	if subject == "" {
		return Profile{}, server.NotFound("person")
	}
	var p Profile
	err := s.DB.QueryRow(ctx, `SELECT u.name, u.email FROM access.users u
		JOIN access.members m ON m.subject = u.id
		WHERE u.id = $1 AND m.tenant = $2`, subject, tenant).Scan(&p.Name, &p.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, server.NotFound("person")
	}
	if err != nil {
		return p, err
	}
	p.Company = s.companyName()
	p.Role = "member"
	if s.isOwner(p.Email) {
		p.Role = "owner"
	}
	return p, nil
}

// SignIn finds or creates the person and adds them to the company workspace:
// the oldest one there is, or a new one with the company name. A person
// never gets a workspace of their own. Workspaces from before, and their
// data, stay untouched.
func (s *Service) SignIn(ctx context.Context, p Person) (id server.Identity, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Keep first sign-ins apart: two people signing in at the same
		// moment must not each create the company workspace.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('access.company'))`); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO access.users (id, issuer, external_id, name, email) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (issuer, external_id) DO UPDATE SET name = EXCLUDED.name, email = EXCLUDED.email RETURNING id`,
			newID("u"), p.Issuer, p.ExternalID, p.Name, p.Email).Scan(&id.Subject); err != nil {
			return err
		}
		company, err := companyID(ctx, tx)
		if err != nil {
			return err
		}
		if company == "" {
			company = newID("w")
			if _, err := tx.Exec(ctx, `INSERT INTO access.workspaces (id, name) VALUES ($1, $2)`, company, s.companyName()); err != nil {
				return err
			}
		}
		id.Tenant = company
		_, err = tx.Exec(ctx, `INSERT INTO access.members (tenant, subject, role) VALUES ($1, $2, 'member')
			ON CONFLICT (tenant, subject) DO NOTHING`, company, id.Subject)
		return err
	})
	return id, err
}

func newID(kind string) string { return kind + "_" + strings.ToLower(rand.Text()) }
