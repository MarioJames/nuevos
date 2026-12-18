package signals

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/server"
)

const (
	// buffer is how many signals a stream may lag behind before it is ended.
	buffer = 64
	// retry is how long Run waits before it listens again after a failure.
	retry      = time.Second
	heartbeat  = 15 * time.Second
	writeLimit = 30 * time.Second // a client that stops reading is disconnected
)

// key is the tenant and person signals are for.
type key struct {
	tenant  string
	subject string
}

// subscriber receives the topics of the signals for one key. C closes when
// the subscriber falls behind, when the connection that listens is lost, or
// when the hub stops: the page then reconnects and reads everything again.
type subscriber struct {
	key key
	c   chan string
}

// Hub hands the signals of PostgreSQL to the open pages of this instance.
// Every instance has one and listens on the same channel, so a signal
// reaches the pages of its person wherever they are connected.
type Hub struct {
	db   *pgxpool.Pool
	mu   sync.Mutex
	subs map[key]map[*subscriber]struct{}
}

func New(db *pgxpool.Pool) *Hub {
	return &Hub{db: db, subs: map[key]map[*subscriber]struct{}{}}
}

func (h *Hub) subscribe(tenant, subject string) *subscriber {
	s := &subscriber{key: key{tenant, subject}, c: make(chan string, buffer)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs[s.key] == nil {
		h.subs[s.key] = map[*subscriber]struct{}{}
	}
	h.subs[s.key][s] = struct{}{}
	return s
}

func (h *Hub) unsubscribe(s *subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.remove(s)
}

// remove requires h.mu.
func (h *Hub) remove(s *subscriber) {
	if _, ok := h.subs[s.key][s]; !ok {
		return
	}
	close(s.c)
	delete(h.subs[s.key], s)
	if len(h.subs[s.key]) == 0 {
		delete(h.subs, s.key)
	}
}

func (h *Hub) dispatch(n note) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[key{n.Tenant, n.Subject}] {
		select {
		case s.c <- n.Topic:
		default:
			h.remove(s) // it falls behind
		}
	}
}

func (h *Hub) dropAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, subs := range h.subs {
		for s := range subs {
			h.remove(s)
		}
	}
}

// Run listens until ctx ends, and connects again after a lost connection.
// Subscribers close whenever it stops listening, since signals may be missed
// meanwhile.
func (h *Hub) Run(ctx context.Context) {
	for {
		err := h.listen(ctx)
		h.dropAll()
		if ctx.Err() != nil {
			return
		}
		slog.Warn("signals: not listening", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

func (h *Hub) listen(ctx context.Context) error {
	conn, err := h.db.Acquire(ctx)
	if err != nil {
		return err
	}
	c := conn.Hijack() // a listening connection never goes back into the pool
	defer c.Close(context.Background())
	if _, err := c.Exec(ctx, `LISTEN `+channel); err != nil {
		return err
	}
	for {
		n, err := c.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var nt note
		if json.Unmarshal([]byte(n.Payload), &nt) == nil && nt.Tenant != "" && nt.Subject != "" {
			h.dispatch(nt)
		}
	}
}

// Handler serves the signals for the caller as server-sent events. who finds
// out who calls, as in every other request of the API.
func (h *Hub) Handler(who func(*http.Request) (*server.Rights, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rights, err := who(r)
		if err != nil {
			writeError(w, err)
			return
		}
		if rights == nil || rights.Subject == "" {
			writeError(w, server.Fail(403, "forbidden", "a person is required"))
			return
		}
		// Subscribe before the first bytes, so that nothing between the two
		// is missed.
		sub := h.subscribe(rights.Tenant, rights.Subject)
		defer h.unsubscribe(sub)

		hdr := w.Header()
		hdr.Set("Content-Type", "text/event-stream")
		hdr.Set("Cache-Control", "no-store")
		hdr.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)

		rc := http.NewResponseController(w)
		write := func(s string) error {
			_ = rc.SetWriteDeadline(time.Now().Add(writeLimit))
			if _, err := w.Write([]byte(s)); err != nil {
				return err
			}
			return rc.Flush()
		}
		if err := write("retry: 3000\n\nevent: ready\ndata: {}\n\n"); err != nil {
			return
		}
		beat := time.NewTicker(heartbeat)
		defer beat.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-beat.C:
				if err := write(": ping\n\n"); err != nil {
					return
				}
			case topic, ok := <-sub.c:
				if !ok {
					return
				}
				b, err := json.Marshal(struct {
					Module string `json:"module"`
				}{topic})
				if err != nil {
					return
				}
				if err := write("event: changed\ndata: " + string(b) + "\n\n"); err != nil {
					return
				}
			}
		}
	})
}

// writeError writes err as the JSON error body of the API: a *server.Error
// with its status, and anything else as an internal error.
func writeError(w http.ResponseWriter, err error) {
	e, ok := errors.AsType[*server.Error](err)
	if !ok || e == nil {
		e = server.Fail(500, "internal", "internal error")
	}
	status := e.Status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	b, mErr := json.Marshal(e)
	if mErr != nil {
		b = []byte(`{"error":{"code":"internal","message":"internal error"}}`)
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
