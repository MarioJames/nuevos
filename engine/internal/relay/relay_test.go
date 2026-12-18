package relay_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/engine/internal/relay"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/platform/testdb"
)

const (
	appA = "nuevos-relay-a"
	appB = "nuevos-relay-b"
)

type pair struct {
	a, b         *relay.Relay
	poolA, poolB *pgxpool.Pool
	cancelA      context.CancelFunc
	cancelB      context.CancelFunc
	doneA, doneB chan struct{}
}

func newPool(t *testing.T, url, app string) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = app
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

// startPair starts two relays on two pools of one test database.
func startPair(t *testing.T) *pair {
	t.Helper()
	url := testdb.New(t)
	poolA := newPool(t, url, appA)
	poolB := newPool(t, url, appB)
	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	a := relay.New(poolA)
	b := relay.New(poolB)
	doneA := make(chan struct{})
	doneB := make(chan struct{})
	go func() {
		defer close(doneA)
		a.Run(ctxA)
	}()
	go func() {
		defer close(doneB)
		b.Run(ctxB)
	}()
	p := &pair{a: a, b: b, poolA: poolA, poolB: poolB, cancelA: cancelA, cancelB: cancelB, doneA: doneA, doneB: doneB}
	t.Cleanup(func() {
		cancelA()
		cancelB()
		for _, w := range []struct {
			name string
			done chan struct{}
		}{{"a", doneA}, {"b", doneB}} {
			select {
			case <-w.done:
			case <-time.After(5 * time.Second):
				t.Errorf("relay %s did not stop", w.name)
			}
		}
		poolA.Close()
		poolB.Close()
	})
	waitListening(t, b, a, "probe-a", 5*time.Second)
	waitListening(t, a, b, "probe-b", 5*time.Second)
	return p
}

// waitListening publishes probe notes on run every 20 ms until listener
// receives one, so listener is known to listen.
func waitListening(t *testing.T, publisher, listener *relay.Relay, run string, timeout time.Duration) {
	t.Helper()
	feed := listener.Subscribe(run)
	defer feed.Close()
	publish := func() {
		err := publisher.Publish(context.Background(), run, store.Event{
			Type: "probe",
			Data: json.RawMessage(`"probe"`),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	publish()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case _, ok := <-feed.C:
			if !ok {
				t.Fatalf("probe feed for %q closed before the relay listened", run)
			}
			return
		case <-tick.C:
			publish()
		case <-deadline.C:
			t.Fatalf("relay did not listen on %q within %s", run, timeout)
		}
	}
}

func mustPublish(t *testing.T, r *relay.Relay, run string, events ...store.Event) {
	t.Helper()
	if err := r.Publish(context.Background(), run, events...); err != nil {
		t.Fatal(err)
	}
}

func mustNote(t *testing.T, f *relay.Feed) relay.Note {
	t.Helper()
	select {
	case n, ok := <-f.C:
		if !ok {
			t.Fatal("feed closed before a note arrived")
		}
		return n
	case <-time.After(5 * time.Second):
		t.Fatal("no note arrived within 5 seconds")
		return relay.Note{}
	}
}

func expectNone(t *testing.T, f *relay.Feed, within time.Duration) {
	t.Helper()
	select {
	case n, ok := <-f.C:
		if !ok {
			t.Fatal("feed closed while no note was expected")
		}
		t.Fatalf("unexpected note: live=%+v stored=%d", n.Live, n.Stored)
	case <-time.After(within):
	}
}

// expectClosed drains buffered notes and returns how many there were.
func expectClosed(t *testing.T, f *relay.Feed, within time.Duration) int {
	t.Helper()
	deadline := time.NewTimer(within)
	defer deadline.Stop()
	drained := 0
	for {
		select {
		case _, ok := <-f.C:
			if !ok {
				return drained
			}
			drained++
		case <-deadline.C:
			t.Fatalf("feed did not close within %s (%d notes drained)", within, drained)
		}
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitReturned(t *testing.T, done chan struct{}, within time.Duration) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(within):
		t.Fatalf("Run did not return within %s", within)
	}
}

func checkLive(t *testing.T, n relay.Note, typ, data string) {
	t.Helper()
	if n.Stored != 0 {
		t.Fatalf("live note has Stored %d, want 0", n.Stored)
	}
	if n.Live == nil {
		t.Fatal("live note has no Live event")
	}
	if n.Live.Type != typ {
		t.Fatalf("live note type is %q, want %q", n.Live.Type, typ)
	}
	if !bytes.Equal(n.Live.Data, []byte(data)) {
		t.Fatalf("live note data is %q, want %q", n.Live.Data, data)
	}
}

func checkStored(t *testing.T, n relay.Note, seq int64) {
	t.Helper()
	if n.Live != nil {
		t.Fatalf("stored note has Live %+v, want nil", n.Live)
	}
	if n.Stored != seq {
		t.Fatalf("stored note is %d, want %d", n.Stored, seq)
	}
}

// Live and stored notes reach the other instance and this one, in order.
func TestLiveAndStoredReachOtherInstance(t *testing.T) {
	p := startPair(t)
	run, other := "run-1", "run-2"
	feedB := p.b.Subscribe(run)
	defer feedB.Close()
	feedA := p.a.Subscribe(run)
	defer feedA.Close()
	feedOther := p.b.Subscribe(other)
	defer feedOther.Close()

	live1 := store.Event{Type: "delta", Data: json.RawMessage(`{"text":"one"}`)}
	stored := store.Event{Seq: 7, Type: "status", Data: json.RawMessage(`{"status":"waiting"}`)}
	live2 := store.Event{Type: "delta", Data: json.RawMessage(`{"text":"two"}`)}
	mustPublish(t, p.a, run, live1)
	mustPublish(t, p.a, run, stored)
	mustPublish(t, p.a, run, live2)

	for _, feed := range []*relay.Feed{feedB, feedA} {
		checkLive(t, mustNote(t, feed), live1.Type, string(live1.Data))
		checkStored(t, mustNote(t, feed), stored.Seq)
		checkLive(t, mustNote(t, feed), live2.Type, string(live2.Data))
	}
	expectNone(t, feedOther, 200*time.Millisecond)
}

// Consecutive stored events collapse to the last number.
func TestConsecutiveStoredCollapseAndTooLarge(t *testing.T) {
	p := startPair(t)
	run := "run-collapse"
	feed := p.b.Subscribe(run)
	defer feed.Close()

	mustPublish(t, p.a, run,
		store.Event{Seq: 3},
		store.Event{Seq: 4},
		store.Event{Seq: 5},
	)
	checkStored(t, mustNote(t, feed), 5)
	expectNone(t, feed, 200*time.Millisecond)

	tooLarge := store.Event{
		Type: "delta",
		Data: json.RawMessage(`"` + strings.Repeat("x", relay.MaxData-1) + `"`),
	}
	if len(tooLarge.Data) != relay.MaxData+1 {
		t.Fatalf("test data is %d bytes, want %d", len(tooLarge.Data), relay.MaxData+1)
	}
	err := p.a.Publish(context.Background(), run, tooLarge)
	if !errors.Is(err, relay.ErrTooLarge) {
		t.Fatalf("publish of too large event gives %v, want ErrTooLarge", err)
	}
	expectNone(t, feed, 200*time.Millisecond)

	exact := store.Event{
		Type: "delta",
		Data: json.RawMessage(`"` + strings.Repeat("x", relay.MaxData-2) + `"`),
	}
	if len(exact.Data) != relay.MaxData {
		t.Fatalf("test data is %d bytes, want %d", len(exact.Data), relay.MaxData)
	}
	mustPublish(t, p.a, run, exact)
	n := mustNote(t, feed)
	if n.Live == nil || !bytes.Equal(n.Live.Data, exact.Data) {
		t.Fatalf("exact-size live note did not arrive intact (live set: %v, stored: %d)",
			n.Live != nil, n.Stored)
	}
}

// A reader that does not read loses its feed after the buffer fills.
func TestSlowReaderFeedCloses(t *testing.T) {
	p := startPair(t)
	run := "run-slow"
	slow := p.b.Subscribe(run)
	defer slow.Close()
	good := p.b.Subscribe(run)

	var seen atomic.Int64
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		for range good.C {
			seen.Add(1)
		}
	}()
	defer func() {
		good.Close()
		<-collected
	}()

	// Publish in batches so the reading feed is known to keep up.
	for i := 1; i <= 300; i++ {
		mustPublish(t, p.a, run, store.Event{
			Type: "delta",
			Data: json.RawMessage(fmt.Sprintf(`{"i":%d}`, i)),
		})
		if i%50 == 0 {
			want := int64(i)
			waitFor(t, fmt.Sprintf("good feed to receive %d notes", want), func() bool {
				return seen.Load() == want
			})
		}
	}

	if drained := expectClosed(t, slow, 5*time.Second); drained != 256 {
		t.Fatalf("slow feed held %d notes when it closed, want 256", drained)
	}

	mustPublish(t, p.a, run, store.Event{
		Type: "delta",
		Data: json.RawMessage(`{"i":301}`),
	})
	waitFor(t, "good feed to keep working", func() bool { return seen.Load() == 301 })
}

// listenPID finds the one LISTEN backend of the pool with app name app.
func listenPID(t *testing.T, pool *pgxpool.Pool, app string) int32 {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT pid, datname, application_name, query
		FROM pg_stat_activity
		WHERE datname = current_database()
			AND application_name = $1
			AND query LIKE 'LISTEN %'`, app)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var pids []int32
	var found []string
	for rows.Next() {
		var pid int32
		var db, application, query string
		if err := rows.Scan(&pid, &db, &application, &query); err != nil {
			t.Fatal(err)
		}
		pids = append(pids, pid)
		found = append(found, fmt.Sprintf("pid=%d datname=%s application_name=%s query=%q", pid, db, application, query))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(pids) != 1 {
		t.Fatalf("matched %d LISTEN backends for application_name %q: %v", len(pids), app, found)
	}
	t.Logf("matching on datname=current_database(), application_name=%q, query LIKE 'LISTEN %%': %s", app, found[0])
	return pids[0]
}

// Losing the listening connection closes feeds, and listening starts again.
func TestLostConnectionListensAgain(t *testing.T) {
	p := startPair(t)
	run := "run-lost"
	feedB := p.b.Subscribe(run)
	defer feedB.Close()
	feedA := p.a.Subscribe(run)
	defer feedA.Close()

	mustPublish(t, p.a, run, store.Event{Type: "delta", Data: json.RawMessage(`{"text":"before"}`)})
	checkLive(t, mustNote(t, feedB), "delta", `{"text":"before"}`)
	checkLive(t, mustNote(t, feedA), "delta", `{"text":"before"}`)

	// The pools carry different application names, so B's backend stands out.
	pid := listenPID(t, p.poolA, appB)
	started := time.Now()
	var terminated bool
	err := p.poolA.QueryRow(context.Background(), `SELECT pg_terminate_backend($1)`, pid).Scan(&terminated)
	if err != nil {
		t.Fatal(err)
	}
	if !terminated {
		t.Fatalf("backend %d was not terminated", pid)
	}
	t.Logf("terminated LISTEN backend pid=%d of relay B", pid)

	expectClosed(t, feedB, 2*time.Second)

	// Relay A is not disturbed by the loss at relay B.
	mustPublish(t, p.a, run, store.Event{Type: "delta", Data: json.RawMessage(`{"text":"at-a"}`)})
	checkLive(t, mustNote(t, feedA), "delta", `{"text":"at-a"}`)

	waitListening(t, p.a, p.b, "probe-b", 2*time.Second)
	t.Logf("relay B listened again after %s", time.Since(started))

	feedAgain := p.b.Subscribe(run)
	defer feedAgain.Close()
	mustPublish(t, p.a, run, store.Event{Type: "delta", Data: json.RawMessage(`{"text":"after"}`)})
	checkLive(t, mustNote(t, feedAgain), "delta", `{"text":"after"}`)
}

// Cancelling the context of Run closes its feeds and makes Run return.
func TestRunContextCancelClosesFeeds(t *testing.T) {
	p := startPair(t)
	run1, run2 := "run-cancel-1", "run-cancel-2"
	feed1 := p.b.Subscribe(run1)
	defer feed1.Close()
	feed2 := p.b.Subscribe(run2)
	defer feed2.Close()
	feedA := p.a.Subscribe(run1)
	defer feedA.Close()

	mustPublish(t, p.a, run1, store.Event{Type: "delta", Data: json.RawMessage(`{"text":"before"}`)})
	checkLive(t, mustNote(t, feed1), "delta", `{"text":"before"}`)
	checkLive(t, mustNote(t, feedA), "delta", `{"text":"before"}`)

	p.cancelB()
	expectClosed(t, feed1, 2*time.Second)
	expectClosed(t, feed2, 2*time.Second)
	waitReturned(t, p.doneB, 2*time.Second)

	// Relay A still works after relay B stopped.
	mustPublish(t, p.a, run1, store.Event{Type: "delta", Data: json.RawMessage(`{"text":"after"}`)})
	checkLive(t, mustNote(t, feedA), "delta", `{"text":"after"}`)
}

// Closing a feed twice, also after the relay stopped, does not panic.
func TestFeedCloseTwiceAndAfterStop(t *testing.T) {
	p := startPair(t)
	run := "run-close"

	feed := p.b.Subscribe(run)
	feed.Close()
	feed.Close()
	expectClosed(t, feed, 2*time.Second)

	stopped := p.b.Subscribe(run)
	p.cancelB()
	waitReturned(t, p.doneB, 2*time.Second)
	expectClosed(t, stopped, 2*time.Second)
	stopped.Close()
	stopped.Close()

	after := p.b.Subscribe(run)
	after.Close()
	after.Close()
	expectClosed(t, after, 2*time.Second)
}
