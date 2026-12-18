package notices_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/notices"
	noticesvc "github.com/MarioJames/nuevos/modules/notices/internal/notices"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

type allowAll struct{}

func (allowAll) Grants(context.Context, string, string) (server.Grants, error) {
	return server.Grants{"*:read": server.All, "*:write": server.All, "*:manage": server.All}, nil
}

func (allowAll) Name(_ context.Context, subject string) (string, error) { return subject, nil }

type env struct {
	t       *testing.T
	h       *host.Host
	handle  http.Handler
	notices module.Notices
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	h, err := host.New(ctx, testdb.New(t), server.Backend("key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.Offers.Add(allowAll{})
	def := module.Definition{
		Name: "notices",
		Open: notices.Open,
	}
	if err := h.Open(ctx, def, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	handle, err := h.Start(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	n, ok := module.Find[module.Notices](h.Offers)
	if !ok {
		t.Fatal("notices module offers no module.Notices")
	}
	return &env{t: t, h: h, handle: handle, notices: n}
}

func (e *env) do(who, method, path, body string) (int, string) {
	e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("X-Tenant-ID", "t")
	r.Header.Set("X-Subject-ID", who)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.handle.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

type item struct {
	Key       string     `json:"key"`
	Kind      string     `json:"kind"`
	Title     string     `json:"title"`
	Href      string     `json:"href"`
	CreatedAt time.Time  `json:"created_at"`
	ReadAt    *time.Time `json:"read_at"`
}

type items struct {
	Items  []item `json:"items"`
	Unread int    `json:"unread"`
}

func (e *env) get(who string) items {
	e.t.Helper()
	code, b := e.do(who, "GET", "/v1/notices/items", "")
	if code != 200 {
		e.t.Fatalf("get items as %q: %d %s", who, code, b)
	}
	var out items
	if err := json.Unmarshal([]byte(b), &out); err != nil {
		e.t.Fatalf("get items: %v: %s", err, b)
	}
	if out.Items == nil {
		e.t.Fatalf("items is null: %s", b)
	}
	return out
}

func (e *env) notify(n module.Notice) error {
	e.t.Helper()
	return pgx.BeginFunc(context.Background(), e.h.DB, func(tx pgx.Tx) error {
		return e.notices.Notify(context.Background(), tx, "t", n)
	})
}

func (e *env) mustNotify(n module.Notice) {
	e.t.Helper()
	if err := e.notify(n); err != nil {
		e.t.Fatalf("notify %+v: %v", n, err)
	}
}

func (e *env) settle(subject, key string) {
	e.t.Helper()
	err := pgx.BeginFunc(context.Background(), e.h.DB, func(tx pgx.Tx) error {
		return e.notices.Settle(context.Background(), tx, "t", subject, key)
	})
	if err != nil {
		e.t.Fatalf("settle %s/%s: %v", subject, key, err)
	}
}

func find(list items, key string) *item {
	for i := range list.Items {
		if list.Items[i].Key == key {
			return &list.Items[i]
		}
	}
	return nil
}

func TestItemsReadAndDelete(t *testing.T) {
	e := newEnv(t)
	if got := e.get("ann"); got.Unread != 0 || len(got.Items) != 0 {
		t.Fatalf("empty items: %+v", got)
	}

	e.mustNotify(module.Notice{Subject: "ann", Key: "schedules/daily", Kind: "waiting", Title: "Daily report", Href: "/schedules"})
	e.mustNotify(module.Notice{Subject: "ann", Key: "chat/c_1", Kind: "done", Title: "First chat", Href: "/chat/c_1"})
	longTitle := strings.Repeat("中", 250)
	e.mustNotify(module.Notice{Subject: "ann", Key: "chat/c_2", Kind: "failed", Title: longTitle, Href: "/chat/c_2"})
	e.mustNotify(module.Notice{Subject: "bob", Key: "chat/c_9", Kind: "done", Title: "Bob chat", Href: "/chat/c_9"})

	// Bad hrefs and kinds are refused and store nothing.
	for _, n := range []module.Notice{
		{Subject: "ann", Key: "chat/bad", Kind: "done", Title: "Bad", Href: "//example.com/x"},
		{Subject: "ann", Key: "chat/bad", Kind: "done", Title: "Bad", Href: "https://example.com/x"},
		{Subject: "ann", Key: "chat/bad", Kind: "other", Title: "Bad", Href: "/chat/bad"},
	} {
		err := e.notify(n)
		if se, ok := errors.AsType[*server.Error](err); !ok || se.Status != 400 {
			t.Errorf("notify %+v: %v, want a 400", n, err)
		}
	}

	got := e.get("ann")
	if got.Unread != 3 || len(got.Items) != 3 {
		t.Fatalf("items: %+v", got)
	}
	if it := find(got, "chat/c_2"); it == nil || len([]rune(it.Title)) != 200 || it.Title != strings.Repeat("中", 200) {
		t.Fatalf("title was not cut at 200 characters: %+v", it)
	}
	if it := find(got, "chat/c_9"); it != nil {
		t.Fatalf("ann sees bob's notice: %+v", *it)
	}
	if bob := e.get("bob"); bob.Unread != 1 || len(bob.Items) != 1 || bob.Items[0].Key != "chat/c_9" {
		t.Fatalf("bob items: %+v", bob)
	}

	// Marking one key read leaves the others unread; bob cannot touch ann's.
	if code, b := e.do("bob", "PUT", "/v1/notices/read", `{}`); code != 204 {
		t.Fatalf("bob read all: %d %s", code, b)
	}
	if code, b := e.do("ann", "PUT", "/v1/notices/read", `{"keys":[""]}`); code != 400 {
		t.Fatalf("empty key: %d %s, want 400", code, b)
	}
	if code, b := e.do("ann", "PUT", "/v1/notices/read", `{"keys":["chat/c_1","chat/missing"]}`); code != 204 {
		t.Fatalf("read one: %d %s", code, b)
	}
	got = e.get("ann")
	if got.Unread != 2 {
		t.Fatalf("unread after reading one: %+v", got)
	}
	if it := find(got, "chat/c_1"); it == nil || it.ReadAt == nil {
		t.Fatalf("read item: %+v", it)
	}
	if it := find(got, "schedules/daily"); it == nil || it.ReadAt != nil {
		t.Fatalf("unread item: %+v", it)
	}
	// An empty keys list marks nothing; an omitted one marks all.
	if code, b := e.do("ann", "PUT", "/v1/notices/read", `{"keys":[]}`); code != 204 {
		t.Fatalf("read none: %d %s", code, b)
	}
	if got = e.get("ann"); got.Unread != 2 {
		t.Fatalf("empty keys list marked notices read: %+v", got)
	}
	if code, b := e.do("ann", "PUT", "/v1/notices/read", `{}`); code != 204 {
		t.Fatalf("read all: %d %s", code, b)
	}
	got = e.get("ann")
	if got.Unread != 0 || len(got.Items) != 3 {
		t.Fatalf("after reading all: %+v", got)
	}
	for _, it := range got.Items {
		if it.ReadAt == nil {
			t.Errorf("item %s is still unread", it.Key)
		}
	}

	// A new notice for the same key is unread again, with the new title.
	e.mustNotify(module.Notice{Subject: "ann", Key: "chat/c_1", Kind: "waiting", Title: "First chat again", Href: "/chat/c_1"})
	got = e.get("ann")
	if got.Unread != 1 || got.Items[0].Key != "chat/c_1" || got.Items[0].Title != "First chat again" || got.Items[0].Kind != "waiting" || got.Items[0].ReadAt != nil {
		t.Fatalf("renewed notice: %+v", got)
	}

	// Only the read ones are removed; settling removes the rest.
	if code, b := e.do("ann", "DELETE", "/v1/notices/items", ""); code != 204 {
		t.Fatalf("delete read: %d %s", code, b)
	}
	got = e.get("ann")
	if len(got.Items) != 1 || got.Items[0].Key != "chat/c_1" || got.Unread != 1 {
		t.Fatalf("after deleting read ones: %+v", got)
	}
	if code, b := e.do("ann", "DELETE", "/v1/notices/items", ""); code != 204 {
		t.Fatalf("delete read again: %d %s", code, b)
	}
	e.settle("ann", "chat/c_1")
	e.settle("ann", "chat/c_1") // settling twice is no error
	if got = e.get("ann"); len(got.Items) != 0 || got.Unread != 0 {
		t.Fatalf("after settling: %+v", got)
	}
}

func TestNewestFifty(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for i := range 55 {
		key := fmt.Sprintf("chat/k%02d", i)
		e.mustNotify(module.Notice{Subject: "ann", Key: key, Kind: "done", Title: key, Href: "/chat/" + key})
		if _, err := e.h.DB.Exec(ctx, `UPDATE notices.notices SET created_at = timestamptz '2026-01-01 00:00:00+00' + $2 * interval '1 minute'
			WHERE tenant = 't' AND subject = 'ann' AND key = $1`, key, i); err != nil {
			t.Fatal(err)
		}
	}
	got := e.get("ann")
	if len(got.Items) != 50 || got.Unread != 55 {
		t.Fatalf("items: %d items, %d unread", len(got.Items), got.Unread)
	}
	if got.Items[0].Key != "chat/k54" || got.Items[49].Key != "chat/k05" {
		t.Fatalf("newest first: first=%s last=%s", got.Items[0].Key, got.Items[49].Key)
	}
}

func TestCleanupRemovesOldNotices(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.mustNotify(module.Notice{Subject: "ann", Key: "chat/old", Kind: "done", Title: "Old", Href: "/chat/old"})
	e.mustNotify(module.Notice{Subject: "ann", Key: "chat/fresh", Kind: "done", Title: "Fresh", Href: "/chat/fresh"})
	if _, err := e.h.DB.Exec(ctx, `UPDATE notices.notices SET created_at = now() - interval '31 days'
		WHERE tenant = 't' AND subject = 'ann' AND key = 'chat/old'`); err != nil {
		t.Fatal(err)
	}
	s := &noticesvc.Service{DB: e.h.DB}
	save, err := s.Cleanup(ctx, module.Task{})
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, e.h.DB, func(tx pgx.Tx) error { return save(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	got := e.get("ann")
	if len(got.Items) != 1 || got.Items[0].Key != "chat/fresh" {
		t.Fatalf("after cleanup: %+v", got)
	}
}

// signalNote is a signal as the stream carries it.
type signalNote struct {
	Tenant  string `json:"t"`
	Subject string `json:"s"`
	Topic   string `json:"m"`
}

// listener holds one connection of the test database open to hear signals.
type listener struct {
	t    *testing.T
	conn *pgxpool.Conn
}

func listen(t *testing.T, db *pgxpool.Pool) *listener {
	t.Helper()
	conn, err := db.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Release)
	if _, err := conn.Exec(context.Background(), `LISTEN nuevos_signals`); err != nil {
		t.Fatal(err)
	}
	return &listener{t: t, conn: conn}
}

func (l *listener) next() signalNote {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	n, err := l.conn.Conn().WaitForNotification(ctx)
	if err != nil {
		l.t.Fatalf("no signal: %v", err)
	}
	var got signalNote
	if err := json.Unmarshal([]byte(n.Payload), &got); err != nil {
		l.t.Fatalf("signal %q: %v", n.Payload, err)
	}
	return got
}

func (l *listener) expect(topic, subject string) {
	l.t.Helper()
	if got, want := l.next(), (signalNote{Tenant: "t", Subject: subject, Topic: topic}); got != want {
		l.t.Fatalf("signal %+v, want %+v", got, want)
	}
}

// none checks that no signal arrives shortly.
func (l *listener) none() {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if n, err := l.conn.Conn().WaitForNotification(ctx); err == nil {
		l.t.Fatalf("unexpected signal %q", n.Payload)
	}
}

func TestSignals(t *testing.T) {
	e := newEnv(t)
	l := listen(t, e.h.DB)

	// A new notice tells the pages of the person.
	e.mustNotify(module.Notice{Subject: "ann", Key: "chat/c_1", Kind: "done", Title: "Chat", Href: "/chat/c_1"})
	l.expect("notices", "ann")

	// Settling a notice that is not there changes nothing.
	e.settle("ann", "chat/missing")
	l.none()

	// Settling one that is there changes the list.
	e.settle("ann", "chat/c_1")
	l.expect("notices", "ann")

	// Marking read updates the unread count in other tabs of the person.
	e.mustNotify(module.Notice{Subject: "ann", Key: "chat/c_2", Kind: "done", Title: "Chat", Href: "/chat/c_2"})
	l.expect("notices", "ann")
	if code, b := e.do("ann", "PUT", "/v1/notices/read", `{"keys":["chat/c_2"]}`); code != 204 {
		t.Fatalf("read: %d %s", code, b)
	}
	l.expect("notices", "ann")
}
