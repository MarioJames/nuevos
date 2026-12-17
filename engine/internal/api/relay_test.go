package api_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/run"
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

func summary(events []sse) (stored string, pieces int) {
	for _, e := range events {
		if e.id != "" {
			stored += e.event + e.id + " "
		} else if e.event == "delta" {
			pieces++
		}
	}
	return strings.TrimSpace(stored), pieces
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
	for name, stream := range map[string]<-chan []sse{"same instance": here, "other instance": there} {
		stored, pieces := summary(<-stream)
		if stored != "user1 status2 assistant3 status4" || pieces != 3000 {
			t.Errorf("%s: %s, %d pieces", name, stored, pieces)
		}
	}
}

// The log completes the stream when the instance that works cannot be asked, and
// when somebody is wrongly said to work on the run.
func TestRelayFallsBackToTheLog(t *testing.T) {
	// A ghost stays longer than an instance takes to see that it lost a run.
	for name, lose := range map[string]func(t *testing.T, db string, a, b client){
		"it stops": func(_ *testing.T, _ string, a, _ client) { a.stop() },
		"a ghost at an address nobody has": func(t *testing.T, db string, _, _ client) {
			exec(t, db, `UPDATE runs.runs SET lease_owner = 'ghost@http://127.0.0.1:1', lease_until = now() + interval '6 seconds'`)
		},
		"a ghost at the other instance": func(t *testing.T, db string, a, _ client) {
			exec(t, db, `UPDATE runs.runs SET lease_owner = 'ghost@`+a.url+`', lease_until = now() + interval '6 seconds'`)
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

// A stream that one instance reads for another is not passed on once more.
func TestRelayDoesNotCircle(t *testing.T) {
	m := newFakeModel(t, hang)
	db := testdb.New(t)
	a := newInstance(t, db, m.URL, run.Options{})
	b := newInstance(t, db, m.URL, run.Options{})
	id := a.create(hi)
	req, _ := http.NewRequest("GET", b.url+"/v1/runs/"+id+"/events?after=2", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Tenant-ID", "tenant-a")
	req.Header.Set("X-Nuevos-Relay", "1")
	began := time.Now()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if body, err := io.ReadAll(res.Body); err != nil || len(body) != 0 || time.Since(began) > 3*time.Second {
		t.Fatalf("%q, %v after %s", body, err, time.Since(began))
	}
}
