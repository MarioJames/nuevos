package devices

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// buffer is how many notes a stream may lag behind before it is ended.
	buffer = 64
	// retry is how long Run waits before it listens again after a failure.
	retry = time.Second
)

// A subscriber receives the payloads it subscribed to: a device id while its
// stream is open, or "done:<call id>" while a tool call waits for a result.
// C closes when the subscriber falls behind, when the connection that listens
// is lost, or when the hub stops: the device then reconnects and reads open
// calls again, and a waiting tool call subscribes again and reads its row.
type subscriber struct {
	device string
	c      chan string
}

// hub hands the notes of PostgreSQL to the open device streams of this
// instance. Every instance has one and listens on the same channel, so a call
// reaches the stream of its device wherever that stream is connected.
type hub struct {
	db        *pgxpool.Pool
	mu        sync.Mutex
	subs      map[string]map[*subscriber]struct{}
	ready     chan struct{}
	readyOnce sync.Once
}

func newHub(db *pgxpool.Pool) *hub {
	return &hub{db: db, subs: map[string]map[*subscriber]struct{}{}, ready: make(chan struct{})}
}

func (h *hub) subscribe(device string) *subscriber {
	s := &subscriber{device: device, c: make(chan string, buffer)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs[device] == nil {
		h.subs[device] = map[*subscriber]struct{}{}
	}
	h.subs[device][s] = struct{}{}
	return s
}

func (h *hub) unsubscribe(s *subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.remove(s)
}

// remove requires h.mu.
func (h *hub) remove(s *subscriber) {
	if _, ok := h.subs[s.device][s]; !ok {
		return
	}
	close(s.c)
	delete(h.subs[s.device], s)
	if len(h.subs[s.device]) == 0 {
		delete(h.subs, s.device)
	}
}

func (h *hub) dispatch(payload string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[payload] {
		select {
		case s.c <- payload:
		default:
			h.remove(s) // it falls behind
		}
	}
}

func (h *hub) dropAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, subs := range h.subs {
		for s := range subs {
			h.remove(s)
		}
	}
}

// Run listens until ctx ends, and connects again after a lost connection.
// Subscribers close whenever it stops listening, since notes may be missed
// meanwhile; the device then reconnects and is sent its open calls again.
func (h *hub) Run(ctx context.Context) {
	for {
		err := h.listen(ctx)
		h.dropAll()
		if ctx.Err() != nil {
			return
		}
		slog.Warn("devices: not listening for new calls", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

func (h *hub) listen(ctx context.Context) error {
	conn, err := h.db.Acquire(ctx)
	if err != nil {
		return err
	}
	c := conn.Hijack() // a listening connection never goes back into the pool
	defer c.Close(context.Background())
	if _, err := c.Exec(ctx, `LISTEN `+devicesChannel); err != nil {
		return err
	}
	h.readyOnce.Do(func() { close(h.ready) })
	for {
		n, err := c.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if n.Payload != "" {
			h.dispatch(n.Payload)
		}
	}
}
