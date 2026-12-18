package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/engine/internal/relay"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/platform/testdb"
)

// listen opens the event stream of a run and returns everything once it ends.
func (c client) listen(id string) <-chan []sse {
	out := make(chan []sse, 1)
	go func() {
		_, b := c.do("GET", "/v1/runs/"+id+"/events", "")
		out <- parseSSE(b)
	}()
	return out
}

func summary(events []sse) (stored, text string) {
	var b strings.Builder
	for _, e := range events {
		if e.id != "" {
			stored += e.event + e.id + " "
		} else if e.event == "delta" {
			var d struct{ Text string }
			if json.Unmarshal([]byte(e.data), &d) == nil {
				b.WriteString(d.Text)
			}
		}
	}
	return strings.TrimSpace(stored), b.String()
}

const hi = `{"model":"m","messages":[{"role":"user","content":"hi"}]}`

// Streamed text is not stored. A client gets it from every instance.
func TestRelayDeliversEveryPiece(t *testing.T) {
	speak := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).Flush()
		<-speak
		for i := range 3000 {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"%d \"}}]}\n\n", i)
			if i%50 == 0 { // as fast as a fast model
				_ = http.NewResponseController(w).Flush()
				time.Sleep(5 * time.Millisecond)
			}
		}
		_, _ = io.WriteString(w, textReply())
	}))
	defer model.Close()
	a, b := newPair(t, model.URL, run.Options{})
	id := a.create(hi)
	here, there := a.listen(id), b.listen(id)
	time.Sleep(300 * time.Millisecond)
	close(speak)
	var want strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&want, "%d ", i)
	}
	for name, stream := range map[string]<-chan []sse{"same instance": here, "other instance": there} {
		stored, text := summary(<-stream)
		if stored != "user1 status2 assistant3 status4" || text != want.String() {
			t.Errorf("%s: %s, text %q", name, stored, text)
		}
	}
}

// A client following a run on another instance gets live events through the
// relay, and the stream ends with all stored events when the owner stops.
func TestRelayFollowsLiveEventsFromAnotherInstance(t *testing.T) {
	m := newFakeModel(t, frames(`{"choices":[{"delta":{"content":"half"}}]}`)+hang, textReply("done"))
	db := testdb.New(t)
	a := newInstance(t, db, m.URL, run.Options{})
	b := newInstance(t, db, m.URL, run.Options{})
	id := a.create(hi)
	until(t, "model call", func() bool { return m.calls() == 1 })

	ctx, cancel := context.WithCancel(context.Background())
	pool, err := pgxpool.New(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		pool.Close()
	})
	r := relay.New(pool)
	go r.Run(ctx)

	stream := b.listen(id)
	// Wait until the relay listens before publishing.
	probe := b.engine.Feed("relay-probe")
	defer probe.Close()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := true; waiting; {
		if err := r.Publish(ctx, "relay-probe", store.Event{Type: "delta", Data: []byte(`{"text":"probe"}`)}); err != nil {
			t.Fatal(err)
		}
		select {
		case n, ok := <-probe.C:
			if ok && n.Live != nil {
				waiting = false
			}
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("relay did not listen")
		}
	}
	time.Sleep(200 * time.Millisecond)
	if err := r.Publish(ctx, id, store.Event{Type: "delta", Data: []byte(`{"text":"from far"}`)}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	a.stop()
	select {
	case events := <-stream:
		stored, text := summary(events)
		if stored != "user1 status2 assistant3 status4" {
			t.Fatalf("stored events: %s", stored)
		}
		if !strings.Contains(text, "from far") {
			t.Fatalf("live text missing: %q", text)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the stream never ended")
	}
}

// The log completes the stream when the instance that works cannot be asked, and
// when somebody is wrongly said to work on the run.
func TestRelayFallsBackToTheLog(t *testing.T) {
	// A ghost stays longer than an instance takes to see that it lost a run.
	for name, lose := range map[string]func(t *testing.T, db string, a, b client){
		"it stops": func(_ *testing.T, _ string, a, _ client) { a.stop() },
		"a ghost": func(t *testing.T, db string, _, _ client) {
			exec(t, db, `UPDATE runs.runs SET lease_owner = 'ghost', lease_until = now() + interval '6 seconds'`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newFakeModel(t, frames(`{"choices":[{"delta":{"content":"half"}}]}`)+hang, textReply("done"))
			db := testdb.New(t)
			a := newInstance(t, db, m.URL, run.Options{})
			b := newInstance(t, db, m.URL, run.Options{})
			id := a.create(hi)
			until(t, "model call", func() bool { return m.calls() == 1 })
			stream := b.listen(id)
			time.Sleep(200 * time.Millisecond)
			lose(t, db, a, b)
			select {
			case events := <-stream:
				if stored, _ := summary(events); stored != "user1 status2 assistant3 status4" {
					t.Fatal(stored)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the stream never ended")
			}
		})
	}
}
