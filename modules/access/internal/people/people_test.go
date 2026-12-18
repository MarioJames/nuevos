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

func open(t *testing.T) (*pgxpool.Pool, context.Context) {
	t.Helper()
	ctx := context.Background()
	db, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := postgres.Migrate(ctx, db, "access", store.Migrations); err != nil {
		t.Fatal(err)
	}
	return db, ctx
}

func notMember(t *testing.T, err error) {
	t.Helper()
	var e *server.Error
	if !errors.As(err, &e) || e.Status != 403 || e.Detail.Code != "not_a_member" {
		t.Fatalf("want 403 not_a_member, got %v", err)
	}
}

func TestTwoPeopleShareOneCompany(t *testing.T) {
	db, ctx := open(t)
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
	// Another person joins the same company, and is a member.
	bob, err := s.SignIn(ctx, Person{"https://id.example.com", "43", "Bob", "bob@example.com"})
	if err != nil || bob.Tenant != ids[0].Tenant || bob.Subject == ids[0].Subject {
		t.Fatal(bob, err)
	}
	// Two people signing in at once on an empty deployment share one company.
	g, err := s.Grants(ctx, bob.Tenant, bob.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if g.Can("agents:read") != server.All || g.Can("agents:write") != server.Own ||
		g.Can("agents:manage") != server.Nothing || g.Can("usage:read") != server.Own {
		t.Fatalf("member grants: %v", g)
	}
	var role string
	if err := db.QueryRow(ctx, `SELECT role FROM access.members WHERE tenant = $1 AND subject = $2`, bob.Tenant, bob.Subject).Scan(&role); err != nil || role != "member" {
		t.Fatal(role, err)
	}
	// The same number at another sign-in service is another person, in the
	// same company.
	other, err := s.SignIn(ctx, Person{"https://other.example.com", "42", "Ann", "ann@example.com"})
	if err != nil || other.Subject == ids[0].Subject || other.Tenant != ids[0].Tenant {
		t.Fatal(other, err)
	}
	if _, err := s.Grants(ctx, ids[0].Tenant, "nobody"); err == nil {
		t.Fatal("a stranger has rights")
	} else {
		notMember(t, err)
	}
	// The account page shows the default company name and the member role.
	p, err := s.Profile(ctx, bob.Tenant, bob.Subject)
	if err != nil || p.Company != DefaultCompany || p.Role != "member" || p.Email != "bob@example.com" {
		t.Fatal(p, err)
	}
}

func TestSimultaneousFirstSignInsShareOneCompany(t *testing.T) {
	db, ctx := open(t)
	s := &Service{DB: db}
	var all sync.WaitGroup
	ids := make([]server.Identity, 4)
	for i := range ids {
		all.Go(func() {
			var err error
			if ids[i], err = s.SignIn(ctx, Person{"https://id.example.com", string(rune('a' + i)), "P", "p@example.com"}); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	for _, id := range ids {
		if id.Tenant == "" || id.Tenant != ids[0].Tenant {
			t.Fatal("two companies were created", ids)
		}
	}
	var workspaces int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM access.workspaces`).Scan(&workspaces); err != nil || workspaces != 1 {
		t.Fatal(workspaces, err)
	}
}

func TestOldestWorkspaceBecomesTheCompany(t *testing.T) {
	db, ctx := open(t)
	// An old deployment: one workspace per person, the oldest is Ann's.
	for _, stmt := range []string{
		`INSERT INTO access.users (id, issuer, external_id, name, email) VALUES ('u_ann', 'test', 'ann', 'Ann', 'ann@example.com'), ('u_bob', 'test', 'bob', 'Bob', 'bob@example.com')`,
		`INSERT INTO access.workspaces (id, name, created_at) VALUES ('w_ann', 'Ann', '2026-01-01'), ('w_bob', 'Bob', '2026-01-02')`,
		`INSERT INTO access.members (tenant, subject, role) VALUES ('w_ann', 'u_ann', 'owner'), ('w_bob', 'u_bob', 'owner')`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{DB: db, Company: "Acme"}
	bob, err := s.SignIn(ctx, Person{"test", "bob", "Bob", "bob@example.com"})
	if err != nil || bob.Tenant != "w_ann" || bob.Subject != "u_bob" {
		t.Fatal(bob, err)
	}
	ann, err := s.SignIn(ctx, Person{"test", "ann", "Ann", "ann@example.com"})
	if err != nil || ann.Tenant != "w_ann" {
		t.Fatal(ann, err)
	}
	// The company name follows the setting once the module starts; the other
	// workspace is untouched.
	if err := s.SyncCompany(ctx); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := db.QueryRow(ctx, `SELECT name FROM access.workspaces WHERE id = 'w_ann'`).Scan(&name); err != nil || name != "Acme" {
		t.Fatal(name, err)
	}
	if err := db.QueryRow(ctx, `SELECT name FROM access.workspaces WHERE id = 'w_bob'`).Scan(&name); err != nil || name != "Bob" {
		t.Fatal(name, err)
	}
	// Bob kept his old membership and joined the company as a member.
	if _, err := s.Grants(ctx, "w_ann", bob.Subject); err != nil {
		t.Fatal(err)
	}
	// A session of the other workspace is refused.
	_, err = s.Grants(ctx, "w_bob", bob.Subject)
	notMember(t, err)
	_, err = s.Grants(ctx, "w_bob", ann.Subject)
	notMember(t, err)
	// So is a backend call for a person in another workspace.
	p, err := s.Profile(ctx, "w_ann", bob.Subject)
	if err != nil || p.Company != "Acme" || p.Role != "member" {
		t.Fatal(p, err)
	}
	// Without a setting the company has the default name, not the name of the
	// person whose workspace it was.
	plain := &Service{DB: db}
	if err := plain.SyncCompany(ctx); err != nil {
		t.Fatal(err)
	}
	p, err = plain.Profile(ctx, "w_ann", ann.Subject)
	if err != nil || p.Company != DefaultCompany {
		t.Fatal(p, err)
	}
	if err := db.QueryRow(ctx, `SELECT name FROM access.workspaces WHERE id = 'w_ann'`).Scan(&name); err != nil || name != DefaultCompany {
		t.Fatal(name, err)
	}
}

func TestOwnerBySettingAndMemberRights(t *testing.T) {
	db, ctx := open(t)
	s := &Service{DB: db, Company: "Acme", Owners: []string{"Boss@Example.com"}}
	boss, err := s.SignIn(ctx, Person{"test", "boss", "Boss", "boss@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	ann, err := s.SignIn(ctx, Person{"test", "ann", "Ann", "ann@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if boss.Tenant != ann.Tenant {
		t.Fatal("boss and ann are not in one company", boss, ann)
	}
	g, err := s.Grants(ctx, boss.Tenant, boss.Subject)
	if err != nil || g.Can("anything:manage") != server.All || g.Can("usage:read") != server.All {
		t.Fatal(g, err)
	}
	srv := &server.Server{Access: s}
	rights := func(id server.Identity) *server.Rights {
		t.Helper()
		r, err := srv.Rights(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	member := rights(ann)
	if _, ok := member.Allow("agents:write", false); ok {
		t.Fatal("a member can change another member's agent")
	}
	if _, ok := member.Allow("agents:read", false); !ok {
		t.Fatal("a member cannot read another member's agent")
	}
	if owner, ok := member.Allow("agents:write", true); !ok || owner != ann.Subject {
		t.Fatal("a member cannot change their own agent", owner, ok)
	}
	if _, ok := member.Allow("agents:manage", true); ok {
		t.Fatal("a member manages")
	}
	owner := rights(boss)
	if _, ok := owner.Allow("agents:write", false); !ok {
		t.Fatal("an owner cannot change another member's agent")
	}
	if _, ok := owner.Allow("agents:manage", false); !ok {
		t.Fatal("an owner cannot manage")
	}
	p, err := s.Profile(ctx, boss.Tenant, boss.Subject)
	if err != nil || p.Company != "Acme" || p.Role != "owner" {
		t.Fatal(p, err)
	}
	// Changing the owners counts at once, without a new sign-in: the
	// settings reload rebuilds the service, and the same identity is
	// judged by the new list.
	reloaded := &Service{DB: db, Company: "Acme", Owners: []string{"ann@example.com"}}
	g, err = reloaded.Grants(ctx, boss.Tenant, boss.Subject)
	if err != nil || g.Can("anything:manage") != server.Nothing || g.Can("agents:write") != server.Own {
		t.Fatal("former owner kept owner rights:", g, err)
	}
	g, err = reloaded.Grants(ctx, ann.Tenant, ann.Subject)
	if err != nil || g.Can("anything:manage") != server.All {
		t.Fatal("new owner has no owner rights:", g, err)
	}
}
