package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/relay"
	"github.com/MarioJames/nuevos/engine/internal/run"
	"github.com/MarioJames/nuevos/engine/internal/store"
)

const (
	heartbeat  = 15 * time.Second
	pollEvery  = time.Second
	writeLimit = 30 * time.Second // a client that stops reading is disconnected
)

// eventWriter sends server-sent events. Stored events carry their sequence
// number as the event id; streamed text has none and cannot be replayed.
type eventWriter struct {
	w   http.ResponseWriter
	rc  *http.ResponseController
	buf bytes.Buffer
}

func newEventWriter(w http.ResponseWriter, code int) *eventWriter {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(code)
	return &eventWriter{w: w, rc: http.NewResponseController(w)}
}

func (o *eventWriter) add(e store.Event) {
	if e.Seq > 0 {
		o.buf.WriteString("id: ")
		o.buf.WriteString(strconv.FormatInt(e.Seq, 10))
		o.buf.WriteByte('\n')
	}
	o.buf.WriteString("event: ")
	o.buf.WriteString(e.Type)
	o.buf.WriteString("\ndata: ")
	o.buf.Write(e.Data) // encoding/json never emits raw newlines
	o.buf.WriteString("\n\n")
}

func (o *eventWriter) flush() error {
	_ = o.rc.SetWriteDeadline(time.Now().Add(writeLimit))
	_, err := o.w.Write(o.buf.Bytes())
	o.buf.Reset()
	if err != nil {
		return err
	}
	return o.rc.Flush()
}

func (o *eventWriter) write(e store.Event) error { o.add(e); return o.flush() }

// follow forwards events until the run settles or the client leaves. The
// subscription only covers this instance. While the run works on another one,
// its live events come from the relay and its stored events from the log.
func (s *service) follow(ctx context.Context, out *eventWriter, sub *run.Subscription, id string, after int64) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	beat, poll := time.NewTicker(heartbeat), time.NewTicker(pollEvery)
	defer beat.Stop()
	defer poll.Stop()

	done := false
	add := func(e store.Event) {
		if e.Seq == 0 {
			out.add(e)
		} else if e.Seq > after && !done {
			out.add(e)
			after, done = e.Seq, settles(e)
		}
	}
	catchUp := func() error {
		events, err := s.store.Events(ctx, id, after)
		for _, e := range events {
			add(e)
		}
		return err
	}
	// take sends everything that is ready in one write.
	take := func(from <-chan store.Event, e store.Event, ok bool) (open bool, err error) {
		for ok && !done {
			if e.Seq > after+1 { // another instance wrote the events in between
				if err := catchUp(); err != nil {
					return true, err // the client must not see e before them
				}
			}
			add(e)
			select {
			case e, ok = <-from:
				continue
			default:
			}
			return true, nil
		}
		return ok, nil
	}
	var feed *relay.Feed
	var notes <-chan relay.Note
	dropFeed := func() {
		if feed != nil {
			feed.Close()
			feed, notes = nil, nil
		}
	}
	defer dropFeed()
	subscribe := func() bool {
		if feed != nil {
			return true
		}
		if s.engine.Working(id) {
			return false
		}
		f := s.engine.Feed(id)
		if s.engine.Working(id) {
			f.Close()
			return false
		}
		feed, notes = f, f.C
		return true
	}
	// Subscribe before the first catchUp, so that nothing between the two is lost.
	if subscribe() {
		if err := catchUp(); err != nil {
			return
		}
	}
	for !done {
		var err error
		var open bool
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			out.buf.WriteString(": ping\n\n")
		case <-poll.C:
			if s.engine.Working(id) {
				dropFeed()
			} else {
				subscribe()
				err = catchUp()
			}
		case n, ok := <-notes:
			switch {
			case !ok:
				dropFeed()
				err = catchUp()
			case s.engine.Working(id):
				dropFeed()
			case n.Live != nil:
				add(*n.Live)
			case n.Stored > after:
				err = catchUp()
			}
		case e, ok := <-sub.C:
			if open, err = take(sub.C, e, ok); !open {
				done = true
			}
		}
		if out.buf.Len() > 0 && out.flush() != nil || err != nil {
			return // the client reconnects with the last id it has
		}
	}
}

func settles(e store.Event) bool {
	if e.Type != run.StatusEvent {
		return false
	}
	var d run.StatusData
	return json.Unmarshal(e.Data, &d) == nil && d.Status.Settled()
}
