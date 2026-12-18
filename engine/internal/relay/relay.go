// Package relay carries the live events of runs between the instances of one
// deployment through PostgreSQL. The instance that works on a run sends them
// with NOTIFY; every instance LISTENs on one channel and hands them to the
// clients it has for that run. Nothing is stored: the log of the run stays what
// counts, and a note that is lost only costs a piece of streamed text.
package relay

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/engine/internal/store"
)

const (
	channel = "nuevos_runs"
	// MaxData is the most bytes of Data that one live event may have: a NOTIFY
	// takes at most 8000 bytes, and the rest of a note is small.
	MaxData    = 6000
	feedBuffer = 256
	retry      = time.Second
)

var ErrTooLarge = errors.New("relay: the data of a live event is larger than MaxData")

// Note is what reaches the instances: a live event (Seq 0, such as "delta"), or
// Stored, the sequence number of an event that is now in the log.
type Note struct {
	Live   *store.Event
	Stored int64
}

// wire is a note as it is sent. The run is part of it, since there is one channel.
type wire struct {
	Run    string          `json:"r"`
	Type   string          `json:"t,omitempty"`
	Data   json.RawMessage `json:"d,omitempty"`
	Stored int64           `json:"s,omitempty"`
}

type Relay struct {
	db    *pgxpool.Pool
	mu    sync.Mutex
	feeds map[string]map[*Feed]struct{}
}

// Feed receives the notes of one run. C closes when the reader falls behind,
// when the connection that listens is lost, or when the relay stops: the reader
// then reads the log and subscribes again.
type Feed struct {
	C   <-chan Note
	c   chan Note
	run string
	r   *Relay
}

func New(db *pgxpool.Pool) *Relay {
	return &Relay{db: db, feeds: map[string]map[*Feed]struct{}{}}
}

// Publish sends events of a run to every instance, this one included. A stored
// event (Seq > 0) goes as its number only, and stored events that follow each
// other as the last number. Notes of one run arrive in the order of the calls
// when the calls for that run do not overlap.
func (r *Relay) Publish(ctx context.Context, run string, events ...store.Event) error {
	for i, e := range events {
		w := wire{Run: run}
		switch {
		case e.Seq > 0 && i+1 < len(events) && events[i+1].Seq > 0:
			continue // the next number says the same
		case e.Seq > 0:
			w.Stored = e.Seq
		case len(e.Data) > MaxData:
			return ErrTooLarge
		default:
			w.Type, w.Data = e.Type, e.Data
		}
		b, err := json.Marshal(w)
		if err != nil {
			return err
		}
		if _, err := r.db.Exec(ctx, `SELECT pg_notify($1, $2)`, channel, string(b)); err != nil {
			return err
		}
	}
	return nil
}

func (r *Relay) Subscribe(run string) *Feed {
	c := make(chan Note, feedBuffer)
	f := &Feed{C: c, c: c, run: run, r: r}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.feeds[run] == nil {
		r.feeds[run] = map[*Feed]struct{}{}
	}
	r.feeds[run][f] = struct{}{}
	return f
}

func (f *Feed) Close() {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	f.r.remove(f)
}

// remove requires r.mu.
func (r *Relay) remove(f *Feed) {
	if _, ok := r.feeds[f.run][f]; !ok {
		return
	}
	close(f.c)
	delete(r.feeds[f.run], f)
	if len(r.feeds[f.run]) == 0 {
		delete(r.feeds, f.run)
	}
}

func (r *Relay) dispatch(w wire) {
	n := Note{Stored: w.Stored}
	if w.Stored == 0 {
		n.Live = &store.Event{Type: w.Type, Data: w.Data}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for f := range r.feeds[w.Run] {
		select {
		case f.c <- n:
		default:
			r.remove(f) // it falls behind
		}
	}
}

func (r *Relay) dropAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, feeds := range r.feeds {
		for f := range feeds {
			r.remove(f)
		}
	}
}

// Run listens until ctx ends, and connects again after a lost connection.
// Feeds close whenever it stops listening, since notes may be missed meanwhile.
func (r *Relay) Run(ctx context.Context) {
	for {
		err := r.listen(ctx)
		r.dropAll()
		if ctx.Err() != nil {
			return
		}
		slog.Warn("relay: not listening", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

func (r *Relay) listen(ctx context.Context) error {
	conn, err := r.db.Acquire(ctx)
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
		var w wire
		if json.Unmarshal([]byte(n.Payload), &w) == nil && w.Run != "" {
			r.dispatch(w)
		}
	}
}
