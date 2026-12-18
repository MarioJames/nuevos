package signals

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

func testPool(t *testing.T, url string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func startHub(t *testing.T, pool *pgxpool.Pool) (*Hub, context.CancelFunc, chan struct{}) {
	t.Helper()
	hub := New(pool)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		hub.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("hub did not stop")
		}
	})
	return hub, cancel, done
}

func send(t *testing.T, pool *pgxpool.Pool, tenant, subject, topic string) {
	t.Helper()
	err := pgx.BeginFunc(context.Background(), pool, func(tx pgx.Tx) error {
		return Send(context.Background(), tx, tenant, subject, topic)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// waitListening sends probe signals on a subject of its own until the hub
// receives one, so that it is known to listen.
func waitListening(t *testing.T, hub *Hub, pool *pgxpool.Pool) {
	t.Helper()
	probe := hub.subscribe("probe", "probe")
	defer hub.unsubscribe(probe)
	deadline := time.After(5 * time.Second)
	for {
		send(t, pool, "probe", "probe", "probe")
		select {
		case topic, ok := <-probe.c:
			if !ok {
				t.Fatal("hub closed the probe subscriber before it listened")
			}
			if topic != "probe" {
				t.Fatalf("probe subscriber got %q, want %q", topic, "probe")
			}
			return
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatal("hub did not listen within 5 seconds")
		}
	}
}

func expectTopic(t *testing.T, s *subscriber, want string) {
	t.Helper()
	select {
	case got, ok := <-s.c:
		if !ok {
			t.Fatalf("subscriber closed before %q arrived", want)
		}
		if got != want {
			t.Fatalf("subscriber got %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no signal arrived within 5 seconds, want %q", want)
	}
}

func expectNone(t *testing.T, s *subscriber, within time.Duration) {
	t.Helper()
	select {
	case got, ok := <-s.c:
		if !ok {
			t.Fatal("subscriber closed while no signal was expected")
		}
		t.Fatalf("unexpected signal %q", got)
	case <-time.After(within):
	}
}

// expectClosed drains the buffered signals and returns how many there were.
func expectClosed(t *testing.T, s *subscriber) int {
	t.Helper()
	deadline := time.After(5 * time.Second)
	drained := 0
	for {
		select {
		case _, ok := <-s.c:
			if !ok {
				return drained
			}
			drained++
		case <-deadline:
			t.Fatalf("subscriber did not close within 5 seconds (%d signals drained)", drained)
		}
	}
}

func TestSignalReachesOnlyItsPerson(t *testing.T) {
	pool := testPool(t, testdb.New(t))
	hub, _, _ := startHub(t, pool)
	waitListening(t, hub, pool)

	right := hub.subscribe("t", "p")
	defer hub.unsubscribe(right)
	otherSubject := hub.subscribe("t", "other")
	defer hub.unsubscribe(otherSubject)
	otherTenant := hub.subscribe("other", "p")
	defer hub.unsubscribe(otherTenant)

	send(t, pool, "t", "p", "notices")
	expectTopic(t, right, "notices")
	expectNone(t, otherSubject, 250*time.Millisecond)
	expectNone(t, otherTenant, 250*time.Millisecond)
	expectNone(t, right, 100*time.Millisecond)
}

func TestRolledBackSignalIsNotDelivered(t *testing.T) {
	pool := testPool(t, testdb.New(t))
	hub, _, _ := startHub(t, pool)
	waitListening(t, hub, pool)

	sub := hub.subscribe("t", "p")
	defer hub.unsubscribe(sub)

	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := Send(context.Background(), tx, "t", "p", "rolled"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(context.Background()); err != nil {
		t.Fatal(err)
	}
	expectNone(t, sub, 250*time.Millisecond)

	send(t, pool, "t", "p", "notices")
	expectTopic(t, sub, "notices")
}

func TestTwoHubsOnOneDatabaseBothDeliver(t *testing.T) {
	url := testdb.New(t)
	poolA := testPool(t, url)
	poolB := testPool(t, url)
	hubA, _, _ := startHub(t, poolA)
	hubB, _, _ := startHub(t, poolB)
	waitListening(t, hubA, poolA)
	waitListening(t, hubB, poolB)

	subA := hubA.subscribe("t", "p")
	defer hubA.unsubscribe(subA)
	subB := hubB.subscribe("t", "p")
	defer hubB.unsubscribe(subB)

	send(t, poolA, "t", "p", "notices")
	expectTopic(t, subA, "notices")
	expectTopic(t, subB, "notices")
}

// sendBatch sends n signals, each in its own transaction: PostgreSQL would
// merge them into one notification in a shared transaction.
func sendBatch(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	for range n {
		send(t, pool, "t", "p", "notices")
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; {
		if ok() {
			return
		}
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A subscriber that does not read is dropped once its buffer fills, without
// holding up a subscriber that reads. Signals go in batches so that the
// reading subscriber is known to keep up.
func TestSlowSubscriberIsDropped(t *testing.T) {
	pool := testPool(t, testdb.New(t))
	hub, _, _ := startHub(t, pool)
	waitListening(t, hub, pool)

	slow := hub.subscribe("t", "p")
	defer hub.unsubscribe(slow)
	fast := hub.subscribe("t", "p")
	var seen atomic.Int64
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		for range fast.c {
			seen.Add(1)
		}
	}()
	defer func() {
		hub.unsubscribe(fast)
		<-collected
	}()

	published := 0
	for published < 80 {
		sendBatch(t, pool, 16)
		published += 16
		want := int64(published)
		eventually(t, "reading subscriber to keep up", func() bool { return seen.Load() == want })
	}
	if drained := expectClosed(t, slow); drained != 64 {
		t.Fatalf("slow subscriber held %d signals when it closed, want 64", drained)
	}

	send(t, pool, "t", "p", "notices")
	eventually(t, "reading subscriber to keep working", func() bool { return seen.Load() == 81 })
}

func whoPerson(tenant, subject string) func(*http.Request) (*server.Rights, error) {
	return func(*http.Request) (*server.Rights, error) {
		return &server.Rights{Identity: server.Identity{Tenant: tenant, Subject: subject}}, nil
	}
}

func TestHandlerErrors(t *testing.T) {
	hub := New(nil)
	for _, c := range []struct {
		name   string
		who    func(*http.Request) (*server.Rights, error)
		status int
		code   string
	}{
		{"not signed in", func(*http.Request) (*server.Rights, error) {
			return nil, server.Fail(401, "unauthorized", "not signed in")
		}, 401, "unauthorized"},
		{"no person", whoPerson("t", ""), 403, "forbidden"},
		{"other error", func(*http.Request) (*server.Rights, error) {
			return nil, errors.New("boom")
		}, 500, "internal"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/v1/system/events", nil)
			hub.Handler(c.who).ServeHTTP(rec, req)
			if rec.Code != c.status {
				t.Fatalf("status %d, want %d (body %s)", rec.Code, c.status, rec.Body)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Fatalf("Content-Type %q, want application/json", ct)
			}
			if body := rec.Body.String(); !strings.Contains(body, `"code":"`+c.code+`"`) {
				t.Fatalf("body %s does not carry code %q", body, c.code)
			}
		})
	}
}

func openStream(t *testing.T, handler http.Handler) (*http.Response, *bufio.Reader) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/system/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp, bufio.NewReader(resp.Body)
}

func readExact(t *testing.T, r io.Reader, want string) {
	t.Helper()
	type result struct {
		got string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		buf := make([]byte, len(want))
		_, err := io.ReadFull(r, buf)
		ch <- result{string(buf), err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("reading %q: %v (got %q)", want, res.err, res.got)
		}
		if res.got != want {
			t.Fatalf("stream wrote %q, want %q", res.got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no %q arrived within 5 seconds", want)
	}
}

func TestHandlerStream(t *testing.T) {
	pool := testPool(t, testdb.New(t))
	hub, _, _ := startHub(t, pool)
	waitListening(t, hub, pool)

	resp, reader := openStream(t, hub.Handler(whoPerson("t", "p")))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type %q, want text/event-stream", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control %q, want no-store", cc)
	}
	if xa := resp.Header.Get("X-Accel-Buffering"); xa != "no" {
		t.Fatalf("X-Accel-Buffering %q, want no", xa)
	}
	readExact(t, reader, "retry: 3000\n\nevent: ready\ndata: {}\n\n")

	send(t, pool, "t", "p", "notices")
	readExact(t, reader, "event: changed\ndata: {\"module\":\"notices\"}\n\n")

	// A signal for another person must not show up here: the next event is
	// the one sent for this person after it.
	send(t, pool, "t", "other", "notices")
	send(t, pool, "t", "p", "chat")
	readExact(t, reader, "event: changed\ndata: {\"module\":\"chat\"}\n\n")
}

func TestRunCancelEndsStream(t *testing.T) {
	pool := testPool(t, testdb.New(t))
	hub, cancel, done := startHub(t, pool)
	waitListening(t, hub, pool)

	_, reader := openStream(t, hub.Handler(whoPerson("t", "p")))
	readExact(t, reader, "retry: 3000\n\nevent: ready\ndata: {}\n\n")

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context ended")
	}

	type result struct {
		got string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(reader)
		ch <- result{string(b), err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("stream did not end cleanly: %v", res.err)
		}
		if res.got != "" {
			t.Fatalf("stream wrote %q after the hub stopped", res.got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream stayed open after the hub stopped")
	}
}
