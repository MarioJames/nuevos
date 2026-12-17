package host_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
)

func wait[T any](t *testing.T, c <-chan T) (v T) {
	t.Helper()
	select {
	case v = <-c:
	case <-time.After(15 * time.Second):
		t.Fatal("nothing arrived")
	}
	return v
}

// One module publishes a fact, another one receives it. Without the second the
// fact goes nowhere and nothing piles up.
func TestFacts(t *testing.T) {
	for _, with := range []bool{true, false} {
		ctx := context.Background()
		h, err := host.New(ctx, testdb.New(t))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		var d module.Deps
		got := make(chan module.Task, 1)
		list := []module.Definition{{Name: "chat", Manifest: module.Manifest{Publishes: []string{"topic_deleted"}}, Open: func(_ context.Context, deps module.Deps) (module.Parts, error) {
			d = deps
			return module.Parts{}, nil
		}}}
		if with {
			list = append(list, module.Definition{Name: "notes", Manifest: module.Manifest{Receives: []string{"chat.topic_deleted"}}, Open: func(context.Context, module.Deps) (module.Parts, error) {
				return module.Parts{Work: map[string]module.Work{"chat.topic_deleted": {Run: func(_ context.Context, t module.Task) (module.Save, error) { got <- t; return nil, nil }}}}, nil
			}})
		}
		for _, m := range list {
			if err := h.Open(ctx, m, nil); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.Start(ctx, true); err != nil {
			t.Fatal(err)
		}
		send := func(topic string) error {
			return pgx.BeginFunc(ctx, h.DB, func(tx pgx.Tx) error { return d.Publish(ctx, tx, topic, "t", map[string]string{"id": "a"}) })
		}
		if err := send("topic_gone"); err == nil || !strings.Contains(err.Error(), "does not declare") {
			t.Fatal(err)
		}
		if err := send("topic_deleted"); err != nil {
			t.Fatal(err)
		}
		if with {
			if task := wait(t, got); task.Tenant != "t" || string(task.Data) != `{"id": "a"}` && string(task.Data) != `{"id":"a"}` {
				t.Fatalf("%+v", task)
			}
			continue
		}
		var n int
		if err := h.DB.QueryRow(ctx, `SELECT count(*) FROM platform.river_job`).Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
}

// What the code handles must match module.json.
func TestManifestMatchesCode(t *testing.T) {
	h, err := host.New(context.Background(), testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	err = h.Open(context.Background(), module.Definition{Name: "a", Manifest: module.Manifest{Receives: []string{"x.y"}}, Open: func(context.Context, module.Deps) (module.Parts, error) { return module.Parts{}, nil }}, nil)
	if err == nil || !strings.Contains(err.Error(), "module.json receives") {
		t.Fatal(err)
	}
}
