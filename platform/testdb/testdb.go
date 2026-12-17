// Package testdb gives every test its own empty database.
package testdb

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// New creates a database on the server in NUEVOS_TEST_DATABASE_URL and drops
// it after the test. Databases that exist already are never touched.
func New(t *testing.T) string {
	t.Helper()
	base := os.Getenv("NUEVOS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("NUEVOS_TEST_DATABASE_URL is not set")
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	name := "nuevos_test_" + strings.ToLower(rand.Text())
	exec(t, base, "CREATE DATABASE "+name)
	t.Cleanup(func() { exec(t, base, "DROP DATABASE "+name+" WITH (FORCE)") })
	u.Path = "/" + name
	return u.String()
}

func exec(t *testing.T, url, sql string) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(context.Background(), sql); err != nil {
		t.Fatal(err)
	}
}
