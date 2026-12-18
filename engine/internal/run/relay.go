package run

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/relay"
	"github.com/MarioJames/nuevos/engine/internal/store"
)

const (
	relayDeltaInterval = 100 * time.Millisecond
	relayTimeout       = 2 * time.Second
)

// publishDelta sends one piece to the local subscribers at once and buffers
// it for the relay, where pieces are coalesced into one event at a time.
func (e *Engine) publishDelta(s *session, text string) {
	b, _ := json.Marshal(map[string]string{"text": text})
	ev := store.Event{Type: deltaEvent, Data: b}
	if e.relay == nil {
		e.hub.publish(s.id, ev)
		return
	}
	s.relayMu.Lock()
	defer s.relayMu.Unlock()
	e.hub.publish(s.id, ev)
	e.addRelayDeltaLocked(s, text)
	if time.Since(s.relayLast) >= relayDeltaInterval {
		e.flushRelayDeltaLocked(s)
	}
}

// publishRetry sends a retry event, after the buffered delta text.
func (e *Engine) publishRetry(s *session, attempt int) {
	b, _ := json.Marshal(map[string]int{"attempt": attempt})
	ev := store.Event{Type: retryEvent, Data: b}
	if e.relay == nil {
		e.hub.publish(s.id, ev)
		return
	}
	s.relayMu.Lock()
	defer s.relayMu.Unlock()
	e.flushRelayDeltaLocked(s)
	e.hub.publish(s.id, ev)
	e.relayPublishLocked(s.id, ev)
}

// publishStored sends stored events to the local subscribers and to the relay,
// after the buffered delta text.
func (e *Engine) publishStored(s *session, events []store.Event) {
	if e.relay == nil {
		e.hub.publish(s.id, events...)
		return
	}
	s.relayMu.Lock()
	defer s.relayMu.Unlock()
	e.flushRelayDeltaLocked(s)
	e.hub.publish(s.id, events...)
	e.relayPublishLocked(s.id, events...)
}

// flushRelayDelta sends the buffered delta text to the relay. A model call
// that has ended flushes, so no text waits behind the stored event of its turn.
func (e *Engine) flushRelayDelta(s *session) {
	if e.relay == nil {
		return
	}
	s.relayMu.Lock()
	defer s.relayMu.Unlock()
	e.flushRelayDeltaLocked(s)
}

// addRelayDeltaLocked buffers text, sending what would not fit into one relay
// event any more. Requiring relayMu, it keeps the pieces in their order.
func (e *Engine) addRelayDeltaLocked(s *session, text string) {
	for text != "" {
		if len(deltaData(s.relayText+text)) <= relay.MaxData {
			s.relayText += text
			return
		}
		n := fitDelta(s.relayText, text)
		if n == 0 { // the buffer already holds a full event
			e.flushRelayDeltaLocked(s)
			continue
		}
		s.relayText += text[:n]
		text = text[n:]
		e.flushRelayDeltaLocked(s)
	}
}

// flushRelayDeltaLocked sends the buffered delta text as one event. It
// requires relayMu.
func (e *Engine) flushRelayDeltaLocked(s *session) {
	if s.relayText == "" || e.relay == nil {
		return
	}
	text := s.relayText
	s.relayText = ""
	s.relayLast = time.Now()
	e.relayPublishLocked(s.id, store.Event{Type: deltaEvent, Data: deltaData(text)})
}

// relayPublishLocked sends events to the relay and only logs a failure: the
// relay must never fail a run. It requires the relayMu of the run.
func (e *Engine) relayPublishLocked(id string, events ...store.Event) {
	if e.relay == nil {
		return
	}
	// Not e.ctx: the retry event of a handover is sent after e.ctx has ended.
	ctx, cancel := context.WithTimeout(context.Background(), relayTimeout)
	defer cancel()
	if err := e.relay.Publish(ctx, id, events...); err != nil {
		slog.Debug("relay publish failed", "run", id, "error", err)
	}
}

func deltaData(text string) []byte {
	b, _ := json.Marshal(map[string]string{"text": text})
	return b
}

// fitDelta returns the byte length of the longest prefix of text that fits,
// together with head, into one delta event. The cut is on a rune boundary.
func fitDelta(head, text string) int {
	var bounds []int
	for i := range text {
		bounds = append(bounds, i)
	}
	bounds = append(bounds, len(text))
	lo, hi := 0, len(bounds)-1 // the empty prefix fits, as head fits on its own
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if len(deltaData(head+text[:bounds[mid]])) <= relay.MaxData {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return bounds[lo]
}
