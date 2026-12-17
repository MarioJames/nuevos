package host_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

// A key comes in through the API, is used by work in the background, and is
// readable nowhere on the way.
func TestSecretFromInputToUse(t *testing.T) {
	const plain = "sk-very-secret-value"
	ctx := context.Background()
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	t.Setenv("NUEVOS_SECRET_KEYS", "k1:"+base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("a"), 32)))
	used := make(chan string, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { used <- r.Header.Get("Authorization") }))
	defer provider.Close()

	h, err := host.New(ctx, testdb.New(t), server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	type input struct {
		Body struct {
			Key server.Secret `json:"key"`
		}
	}
	err = h.Open(ctx, module.Definition{Name: "models", Open: func(_ context.Context, d module.Deps) (module.Parts, error) {
		server.Handle(d.API, "PUT /key", "manage", func(ctx context.Context, me *server.Caller, in *input) (server.None, error) {
			slog.Info("saving", "input", in)
			return server.None{}, pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
				if err := d.Secrets.Put(ctx, tx, me.Tenant, "openai", in.Body.Key); err != nil {
					return err
				}
				return d.Enqueue(ctx, tx, "check", me.Tenant, nil)
			})
		})
		return module.Parts{Work: map[string]module.Work{"check": {Run: func(ctx context.Context, task module.Task) (module.Save, error) {
			k, err := d.Secrets.Get(ctx, task.Tenant, "openai")
			if err != nil {
				return nil, err
			}
			r, _ := http.NewRequestWithContext(ctx, "GET", provider.URL, nil)
			r.Header.Set("Authorization", "Bearer "+k.Reveal())
			res, err := http.DefaultClient.Do(r)
			if err == nil {
				res.Body.Close()
			}
			return nil, errors.Join(err)
		}}}}, nil
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	api, err := h.Start(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, body string) (int, string) {
		r := httptest.NewRequest(method, "/v1/models/key", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer key")
		r.Header.Set("X-Tenant-ID", "t")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		b, _ := io.ReadAll(w.Body)
		return w.Code, string(b)
	}
	if code, b := do("PUT", `{"key":"`+plain+`"}`); code != 204 {
		t.Fatal(code, b)
	}
	select {
	case got := <-used:
		if got != "Bearer "+plain {
			t.Fatal("the provider got something else")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("not used")
	}
	_, wrong := do("PUT", `{"key":"`+plain+`","other":1}`)
	rows, _ := h.DB.Query(ctx, `SELECT format('%I.%I', schemaname, tablename) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')`)
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(tables) < 3 {
		t.Fatal(tables, err)
	}
	var stored strings.Builder
	for _, table := range tables {
		var s *string
		if err := h.DB.QueryRow(ctx, `SELECT string_agg(x::text, ' ') FROM `+table+` x`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		if s != nil {
			stored.WriteString(*s)
		}
	}
	hex := "736b2d766572792d736563726574" // bytea is shown in hex
	for where, text := range map[string]string{"refused input": wrong, "log": logs.String(), "database": stored.String()} {
		if strings.Contains(text, plain) || strings.Contains(text, hex) {
			t.Errorf("the key can be read in the %s: %s", where, text)
		}
	}
}
