package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/engine"
	"github.com/MarioJames/nuevos/platform/secrets"
	"github.com/MarioJames/nuevos/platform/settings"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

// testSecrets are saved for every section by withSecrets.
var testSecrets = map[string]string{"k": "k", "oidc": "oidc-secret", "openai": "o", "anthropic": "a", "local": "l", "jit": "dev-only-jit-key-0123456789abcdef", apiKey: "key"}

// withSecrets is a test database in which every section has testSecrets.
func withSecrets(t *testing.T) string {
	t.Helper()
	url := testdb.New(t)
	t.Setenv("NUEVOS_SECRET_KEYS", "k1:"+base64.StdEncoding.EncodeToString(make([]byte, 32)))
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	must(t, err)
	defer db.Close()
	must(t, settings.Migrate(ctx, db))
	vault, err := secrets.Open(ctx, db, "k1:"+base64.StdEncoding.EncodeToString(make([]byte, 32)))
	must(t, err)
	names := []string{engine.Name, settings.Platform}
	for _, m := range modules {
		names = append(names, m.Name)
	}
	must(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, section := range names {
			for name, value := range testSecrets {
				if err := vault.For(section).Put(ctx, tx, "", name, server.NewSecret(value)); err != nil {
					return err
				}
			}
		}
		return nil
	}))
	return url
}

func newCLI(t *testing.T) (*cli, *bytes.Buffer) {
	t.Helper()
	url := withSecrets(t)
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	must(t, err)
	t.Cleanup(db.Close)
	vault, err := secrets.Open(ctx, db, os.Getenv("NUEVOS_SECRET_KEYS"))
	must(t, err)
	out := &bytes.Buffer{}
	return &cli{databaseURL: url, db: db, vault: vault, out: out, in: strings.NewReader("")}, out
}

const minimal = `{"runs":{"models":{"m":{"base_url":"http://127.0.0.1:1","api_key_secret":"k"}}},"knowledge":{"embedding":{"base_url":"http://127.0.0.1:1","api_key_secret":"k","model":"e"}}}`

func TestSettingsCommands(t *testing.T) {
	ctx := context.Background()
	c, out := newCLI(t)
	file := filepath.Join(t.TempDir(), "s.json")
	write := func(s string) { must(t, os.WriteFile(file, []byte(s), 0o600)) }
	saved := func() string {
		out.Reset()
		must(t, c.settings(ctx, []string{"get"}))
		return out.String()
	}

	// Nothing is saved when the settings would not start.
	write(`{"runs":{"models":{"m":{"base_url":"http://127.0.0.1:1","api_key_secret":"missing"}}}}`)
	if err := c.settings(ctx, []string{"set", file}); err == nil || !strings.Contains(err.Error(), `"missing" is not set`) {
		t.Fatalf("missing secret: %v", err)
	}
	write(`{"runs":{}, "nope":{}}`)
	if err := c.settings(ctx, []string{"set", file}); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("unknown section: %v", err)
	}
	if got := saved(); got != "{}\n" {
		t.Fatalf("saved although refused: %s", got)
	}

	write(minimal)
	must(t, c.settings(ctx, []string{"set", file}))
	if got := saved(); !strings.Contains(got, `"knowledge"`) || !strings.Contains(got, `"runs"`) {
		t.Fatalf("get: %s", got)
	}
	// A module can be switched off; without runs nothing starts.
	must(t, c.settings(ctx, []string{"unset", "knowledge"}))
	if got := saved(); strings.Contains(got, `"knowledge"`) {
		t.Fatalf("unset: %s", got)
	}
	if err := c.settings(ctx, []string{"unset", "runs"}); err == nil || !strings.Contains(err.Error(), "nothing was saved") {
		t.Fatalf("without runs: %v", err)
	}

	// Secrets: from the standard input, listed by name only.
	c.in = strings.NewReader("sk-very-secret\n")
	must(t, c.secret(ctx, []string{"set", "web", "tavily"}))
	out.Reset()
	must(t, c.secret(ctx, []string{"list"}))
	if !strings.Contains(out.String(), "web\ttavily\t") || strings.Contains(out.String(), "sk-very-secret") {
		t.Fatalf("list: %s", out)
	}
	v, err := c.vault.For("web").Get(ctx, "", "tavily")
	if err != nil || v.Reveal() != "sk-very-secret" {
		t.Fatalf("saved value: %q %v", v.Reveal(), err)
	}
	c.in = strings.NewReader("")
	if err := c.secret(ctx, []string{"set", "web", "tavily"}); err == nil {
		t.Fatal("an empty secret was accepted")
	}
	if err := c.secret(ctx, []string{"set", "nope", "x"}); err == nil {
		t.Fatal("a secret of an unknown section was accepted")
	}
	must(t, c.secret(ctx, []string{"unset", "web", "tavily"}))
	if _, err := c.vault.For("web").Get(ctx, "", "tavily"); err == nil {
		t.Fatal("unset kept the secret")
	}
}

func TestStartNeedsSettings(t *testing.T) {
	c, _ := newCLI(t)
	if err := c.serve(context.Background()); err == nil || !strings.Contains(err.Error(), "nuevos settings set") {
		t.Fatalf("empty database: %v", err)
	}
	must(t, c.migrate(context.Background())) // nothing to bring up to date yet
}

// A change reaches a process that watches, also when it is a secret.
func TestChangesAreAnnounced(t *testing.T) {
	c, _ := newCLI(t)
	ctx, cancel := context.WithCancel(context.Background())
	changed := make(chan struct{}, 10)
	done := make(chan struct{})
	go func() { settings.Watch(ctx, c.db, func() { changed <- struct{}{} }); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(300 * time.Millisecond) // listening
	c.in = strings.NewReader(minimal)
	must(t, c.settings(ctx, []string{"set", "-"}))
	c.in = strings.NewReader("x")
	must(t, c.secret(ctx, []string{"set", "runs", "other"}))
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no announcement")
	}
	// Close changes count once.
	select {
	case <-changed:
		t.Fatal("two calls for changes that came together")
	case <-time.After(time.Second):
	}
}
