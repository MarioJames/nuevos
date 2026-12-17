package run

import (
	"sync"

	"github.com/MarioJames/nuevos/engine/internal/store"
)

const subscriberBuffer = 256

// Subscription receives the live events of one run. C closes when the
// subscriber falls behind or the server stops; the client then reconnects and
// replays from the last sequence number it saw.
type Subscription struct {
	C  chan store.Event
	id string
	h  *hub
}

type hub struct {
	mu   sync.Mutex
	subs map[string]map[*Subscription]struct{}
}

func (h *hub) subscribe(id string) *Subscription {
	s := &Subscription{make(chan store.Event, subscriberBuffer), id, h}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs[id] == nil {
		h.subs[id] = map[*Subscription]struct{}{}
	}
	h.subs[id][s] = struct{}{}
	return s
}

func (s *Subscription) Close() {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	s.h.remove(s)
}

// remove requires h.mu.
func (h *hub) remove(s *Subscription) {
	if _, ok := h.subs[s.id][s]; !ok {
		return
	}
	close(s.C)
	delete(h.subs[s.id], s)
	if len(h.subs[s.id]) == 0 {
		delete(h.subs, s.id)
	}
}

func (h *hub) watched(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs[id]) > 0
}

func (h *hub) publish(id string, events ...store.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[id] {
		for _, e := range events {
			select {
			case s.C <- e:
				continue
			default:
			}
			h.remove(s)
			break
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
