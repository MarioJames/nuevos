package secrets

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/queue"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

var ctx = context.Background()

func key(name string) string {
	return name + ":" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte(name[1:]), 32))
}

func pool(t testing.TB) *pgxpool.Pool {
	db, err := pgxpool.New(ctx, testdb.New(t.(*testing.T)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := queue.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	return db
}

func put(t *testing.T, db *pgxpool.Pool, s module.Secrets, tenant, name, v string) {
	t.Helper()
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return s.Put(ctx, tx, tenant, name, server.NewSecret(v)) }); err != nil {
		t.Fatal(err)
	}
}

func TestSecrets(t *testing.T) {
	db := pool(t)
	v, err := Open(ctx, db, key("k1"))
	if err != nil {
		t.Fatal(err)
	}
	s := v.For("models")
	for i := range 1200 {
		put(t, db, s, "t", fmt.Sprint("p", i), fmt.Sprint("sk-plain-", i))
	}
	put(t, db, s, "t", "same", "sk-plain-0")
	if got, err := s.Get(ctx, "t", "p7"); err != nil || got.Reveal() != "sk-plain-7" {
		t.Fatal(err)
	}
	var plain, distinct int
	if err := db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE position('sk-plain'::bytea in sealed) > 0), count(DISTINCT sealed) FROM platform.secrets`).Scan(&plain, &distinct); err != nil || plain != 0 || distinct != 1201 {
		t.Fatal(plain, distinct, err)
	}
	if _, err := s.Get(ctx, "other", "p7"); !errors.Is(err, module.ErrNoSecret) {
		t.Fatal(err)
	}
	if _, err := v.For("chat").Get(ctx, "t", "p7"); !errors.Is(err, module.ErrNoSecret) {
		t.Fatal(err)
	}
	// Somebody who can write to the database copies a secret to where they can use it.
	for _, where := range []string{`'models', 'other', 'p7'`, `'chat', 't', 'p7'`, `'models', 't', 'p7-copy'`} {
		if _, err := db.Exec(ctx, `INSERT INTO platform.secrets SELECT `+where+`, key_name, sealed FROM platform.secrets WHERE name = 'p7' AND module = 'models' AND tenant = 't'`); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range [][3]string{{"models", "other", "p7"}, {"chat", "t", "p7"}, {"models", "t", "p7-copy"}} {
		if got, err := v.For(c[0]).Get(ctx, c[1], c[2]); err == nil || got.Reveal() != "" {
			t.Error("a copied secret was decrypted", c)
		}
	}
	if _, err := db.Exec(ctx, `DELETE FROM platform.secrets WHERE tenant = 'other' OR module = 'chat' OR name = 'p7-copy'`); err != nil {
		t.Fatal(err)
	}

	// The main key changes. Then the old one can go.
	if _, err := Open(ctx, db, key("k2")); err == nil || !strings.Contains(err.Error(), `"k1"`) {
		t.Fatal("started without a key that is needed:", err)
	}
	if _, err := Open(ctx, db, ""); err == nil {
		t.Fatal("started without any key")
	}
	if _, err := Open(ctx, db, key("k2")+","+key("k1")); err != nil {
		t.Fatal(err)
	}
	if v, err = Open(ctx, db, key("k2")); err != nil {
		t.Fatal(err)
	}
	if got, err := v.For("models").Get(ctx, "t", "p1199"); err != nil || got.Reveal() != "sk-plain-1199" {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return v.For("models").Delete(ctx, tx, "t", "p1199") }); err != nil {
		t.Fatal(err)
	}
	if _, err := v.For("models").Get(ctx, "t", "p1199"); !errors.Is(err, module.ErrNoSecret) {
		t.Fatal(err)
	}
}

func TestNoKeyNoPlainText(t *testing.T) {
	db := pool(t)
	v, err := Open(ctx, db, "")
	if err != nil {
		t.Fatal(err)
	}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return v.For("m").Put(ctx, tx, "t", "n", server.NewSecret("x")) })
	if err == nil || !strings.Contains(err.Error(), "NUEVOS_SECRET_KEYS") {
		t.Fatal(err)
	}
	for _, bad := range []string{"k1", "k1:c2hvcnQ=", ":" + strings.TrimPrefix(key("k1"), "k1:"), key("k1") + "," + key("k1")} {
		if _, err := Open(ctx, db, bad); err == nil || strings.Contains(err.Error(), "c2hvcnQ") {
			t.Error(bad, err)
		}
	}
}

// The usual ways in which a key ends up in a log or an answer.
func TestNotPrinted(t *testing.T) {
	s := server.NewSecret("sk-plain")
	var b bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&b, nil))
	log.Info("x", "key", s, "in", struct{ Key server.Secret }{s})
	fmt.Fprintf(&b, "%v %+v %#v %s %q", s, struct{ K server.Secret }{s}, s, s, s)
	fmt.Fprintf(&b, "%v %+v %#v", struct{ k server.Secret }{s}, struct{ k server.Secret }{s}, struct{ k server.Secret }{s}) // fmt cannot call methods here
	fmt.Fprint(&b, fmt.Errorf("failed with %v", s))
	if _, err := json.Marshal(struct{ K server.Secret }{s}); err == nil {
		t.Error("it can be sent")
	}
	if strings.Contains(b.String(), "sk-plain") {
		t.Fatal(b.String())
	}
}

func BenchmarkOpen(b *testing.B) {
	v := &Vault{current: "k1", keys: map[string][]byte{"k1": bytes.Repeat([]byte("a"), 32)}}
	sealed, _ := v.seal("m", "t", "n", []byte("sk-0123456789012345678901234567890123456789"))
	for b.Loop() {
		if _, err := v.open("k1", "m", "t", "n", sealed); err != nil {
			b.Fatal(err)
		}
	}
}
