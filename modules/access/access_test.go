package access_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/module"
	accesspkg "github.com/MarioJames/nuevos/modules/access"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

func openAccess(t *testing.T, config string) (*host.Host, http.Handler, error) {
	t.Helper()
	ctx := context.Background()
	h, err := host.New(ctx, testdb.New(t), server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	def := module.Definition{Name: "access", Open: accesspkg.Open}
	if err := h.Open(ctx, def, []byte(config)); err != nil {
		return nil, nil, err
	}
	handle, err := h.Start(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	return h, handle, nil
}

func TestOwnersMustBeValidEmails(t *testing.T) {
	if _, _, err := openAccess(t, `{"owners":["not-an-email"]}`); err == nil || !strings.Contains(err.Error(), "e-mail") {
		t.Fatalf("owners: %v", err)
	}
}

func TestCompanyAndOwnersFromSettings(t *testing.T) {
	h, handle, err := openAccess(t, `{"company":"Acme","owners":["Ann@Example.com"]}`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// Ann's old personal workspace is the oldest, so it is the company.
	for _, stmt := range []string{
		`INSERT INTO access.users (id, issuer, external_id, name, email) VALUES ('u_ann', 'test', 'ann', 'Ann', 'ann@example.com')`,
		`INSERT INTO access.workspaces (id, name) VALUES ('w1', 'Ann')`,
		`INSERT INTO access.members (tenant, subject, role) VALUES ('w1', 'u_ann', 'member')`,
	} {
		if _, err := h.DB.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	me := func() (int, string) {
		r := httptest.NewRequest("GET", "/v1/access/me", nil)
		r.Header.Set("Authorization", "Bearer key")
		r.Header.Set("X-Tenant-ID", "w1")
		r.Header.Set("X-Subject-ID", "u_ann")
		w := httptest.NewRecorder()
		handle.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	code, b := me()
	if code != 200 || !strings.Contains(b, `"company":"Acme"`) || !strings.Contains(b, `"role":"owner"`) {
		t.Fatalf("me: %d %s", code, b)
	}
	// The stored role says member; the setting makes Ann an owner, which
	// the system endpoint shows as full rights.
	r := httptest.NewRequest("GET", "/v1/system/me", nil)
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("X-Tenant-ID", "w1")
	r.Header.Set("X-Subject-ID", "u_ann")
	w := httptest.NewRecorder()
	handle.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"access:read":"all"`) {
		t.Fatalf("system me: %d %s", w.Code, w.Body.String())
	}
}
