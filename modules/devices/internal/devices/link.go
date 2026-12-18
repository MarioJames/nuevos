package devices

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

const (
	maxResultBody = 256 << 10 // 256 KiB
	heartbeat     = 15 * time.Second
	seenEvery     = 30 * time.Second
	writeLimit    = 30 * time.Second
)

type pairLimiter struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

func newPairLimiter() *pairLimiter {
	return &pairLimiter{fails: map[string][]time.Time{}}
}

// blocked reports whether this address already failed ten times in a minute.
func (l *pairLimiter) blocked(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(ip, time.Now())) >= 10
}

func (l *pairLimiter) record(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.fails[ip] = append(l.prune(ip, now), now)
}

// prune drops failures of a minute ago and returns the rest. Requires l.mu.
func (l *pairLimiter) prune(ip string, now time.Time) []time.Time {
	kept := l.fails[ip][:0]
	for _, at := range l.fails[ip] {
		if now.Sub(at) < time.Minute {
			kept = append(kept, at)
		}
	}
	if len(kept) == 0 {
		delete(l.fails, ip)
	} else {
		l.fails[ip] = kept
	}
	return kept
}

func clientIP(r *http.Request) string {
	if ip, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return ip
	}
	return r.RemoteAddr
}

type linkDevice struct {
	Tenant  string
	ID      string
	Subject string
}

func writeFail(w http.ResponseWriter, e *server.Error) {
	b, err := json.Marshal(e)
	if err != nil {
		b = []byte(`{"error":{"code":"internal","message":"internal error"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.Status)
	_, _ = w.Write(b)
}

func fail(w http.ResponseWriter, status int, code, message string) {
	writeFail(w, server.Fail(status, code, message))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// RoutesLink adds the routes of the device client. They are public, because a
// device is recognised by its own token and not by a sign-in.
func (s *Service) RoutesLink(api *server.Group) {
	api.Public("POST /link/pair", s.pairDevice)
	api.Public("GET /link/calls", s.streamCalls)
	api.Public("POST /link/calls/{id}", s.postResult)
	api.Public("POST /link/calls/{id}/events", s.postAgentEvents)
}

type pairRequest struct {
	Code string `json:"code"`
	Name string `json:"name"`
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

func unknownDevice(w http.ResponseWriter) {
	fail(w, http.StatusUnauthorized, "unknown_device", "this device is not paired any more; pair it again")
}

// deviceByToken finds a device by the token of Authorization: Device <token>.
func (s *Service) deviceByToken(w http.ResponseWriter, r *http.Request) (linkDevice, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Device") || strings.TrimSpace(token) == "" {
		unknownDevice(w)
		return linkDevice{}, false
	}
	var dev linkDevice
	err := s.DB.QueryRow(r.Context(), `SELECT tenant, id, subject FROM devices.devices WHERE token_hash = $1`,
		hashOf(strings.TrimSpace(token))).Scan(&dev.Tenant, &dev.ID, &dev.Subject)
	if errors.Is(err, pgx.ErrNoRows) {
		unknownDevice(w)
		return linkDevice{}, false
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "devices: finding a device by its token", "error", err)
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return linkDevice{}, false
	}
	return dev, true
}

func (s *Service) deviceExists(ctx context.Context, tenant, id string) (bool, error) {
	var exists bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT FROM devices.devices WHERE tenant = $1 AND id = $2)`, tenant, id).Scan(&exists)
	return exists, err
}

// pairDevice pairs a device with a one-time code. The code is used in the same
// transaction that makes the device, so it cannot be used twice.
func (s *Service) pairDevice(w http.ResponseWriter, r *http.Request) {
	var in pairRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "the body must be JSON with code, name, os and arch")
		return
	}
	name, err := cleanName(in.Name)
	if err != nil {
		if e, ok := errors.AsType[*server.Error](err); ok {
			writeFail(w, e)
		} else {
			fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		}
		return
	}
	osName, errOS := cleanShort(in.OS, "os")
	arch, errArch := cleanShort(in.Arch, "arch")
	if errOS != nil || errArch != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "os and arch may have at most 32 characters")
		return
	}
	ip := clientIP(r)
	limiter := s.pairLimiter()
	if limiter.blocked(ip) {
		fail(w, http.StatusTooManyRequests, "too_many_attempts", "too many pairing attempts; try again in a minute")
		return
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	id := newDeviceID()
	invalid := false
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var tenant, subject string
		var expires time.Time
		err := tx.QueryRow(ctx, `DELETE FROM devices.pairings WHERE code_hash = $1
			RETURNING tenant, subject, expires_at`, hashOf(normalizeCode(in.Code))).Scan(&tenant, &subject, &expires)
		if errors.Is(err, pgx.ErrNoRows) {
			invalid = true
			return nil
		}
		if err != nil {
			return err
		}
		if !expires.After(time.Now()) {
			invalid = true
			return nil // the expired code is deleted with this transaction
		}
		if _, err := tx.Exec(ctx, `INSERT INTO devices.devices (tenant, id, subject, name, os, arch, token_hash)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, tenant, id, subject, name, osName, arch, hashOf(token)); err != nil {
			return err
		}
		return s.signal(ctx, tx, tenant, subject)
	})
	if invalid {
		limiter.record(ip)
		fail(w, http.StatusBadRequest, "invalid_code", "this pairing code is not valid or is no longer valid")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "devices: pairing a device", "error", err)
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Device string `json:"device"`
		Token  string `json:"token"`
	}{Device: id, Token: token})
}

// touchSeen records that a device is there, and says so to its open pages when
// asked. It reports false when the device was removed.
func (s *Service) touchSeen(ctx context.Context, dev linkDevice, tell bool) (bool, error) {
	found := false
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE devices.devices SET seen_at = now() WHERE tenant = $1 AND id = $2`, dev.Tenant, dev.ID)
		if err != nil {
			return err
		}
		found = tag.RowsAffected() > 0
		if !found || !tell {
			return nil
		}
		return s.signal(ctx, tx, dev.Tenant, dev.Subject)
	})
	return found, err
}

// sendCalls writes every open call of the device that this stream has not sent.
func (s *Service) sendCalls(ctx context.Context, dev linkDevice, sent map[string]bool, write func(string) error) error {
	rows, _ := s.DB.Query(ctx, `SELECT id, kind, input FROM devices.calls
		WHERE tenant = $1 AND device_id = $2 AND done_at IS NULL ORDER BY created_at, id`, dev.Tenant, dev.ID)
	type call struct {
		ID    string
		Kind  string
		Input json.RawMessage
	}
	calls, err := pgx.CollectRows(rows, pgx.RowToStructByPos[call])
	if err != nil {
		return err
	}
	for _, c := range calls {
		if sent[c.ID] {
			continue
		}
		b, err := json.Marshal(struct {
			ID    string          `json:"id"`
			Kind  string          `json:"kind"`
			Input json.RawMessage `json:"input"`
		}{ID: c.ID, Kind: c.Kind, Input: c.Input})
		if err != nil {
			return err
		}
		if err := write("event: call\ndata: " + string(b) + "\n\n"); err != nil {
			return err
		}
		sent[c.ID] = true
	}
	return nil
}

// sendAgentControl writes the decisions and cancels of open agent turns
// that this stream has not sent yet. A fresh stream has sent none, so a
// reconnect repeats them all; the client ignores repeats.
func (s *Service) sendAgentControl(ctx context.Context, dev linkDevice, sentDecisions, sentCancels map[string]bool, write func(string) error) error {
	rows, _ := s.DB.Query(ctx, `SELECT id, cancelled_at IS NOT NULL FROM devices.calls
		WHERE tenant = $1 AND device_id = $2 AND kind = $3 AND done_at IS NULL ORDER BY created_at, id`,
		dev.Tenant, dev.ID, kindAgent)
	type openCall struct {
		ID        string
		Cancelled bool
	}
	opens, err := pgx.CollectRows(rows, pgx.RowToStructByPos[openCall])
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(opens))
	for _, c := range opens {
		ids = append(ids, c.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	rows, _ = s.DB.Query(ctx, `SELECT call_id, request, allow FROM devices.agent_decisions
		WHERE tenant = $1 AND call_id = ANY($2) ORDER BY created_at, call_id, request`, dev.Tenant, ids)
	type decision struct {
		Call    string
		Request string
		Allow   bool
	}
	decisions, err := pgx.CollectRows(rows, pgx.RowToStructByPos[decision])
	if err != nil {
		return err
	}
	for _, d := range decisions {
		key := d.Call + "\x00" + d.Request
		if sentDecisions[key] {
			continue
		}
		b, err := json.Marshal(struct {
			Call    string `json:"call"`
			Request string `json:"request"`
			Allow   bool   `json:"allow"`
		}{Call: d.Call, Request: d.Request, Allow: d.Allow})
		if err != nil {
			return err
		}
		if err := write("event: decision\ndata: " + string(b) + "\n\n"); err != nil {
			return err
		}
		sentDecisions[key] = true
	}
	// Decisions go first, so a reconnected device hears the person's answers
	// before a cancel that came after them.
	for _, c := range opens {
		if !c.Cancelled || sentCancels[c.ID] {
			continue
		}
		b, err := json.Marshal(struct {
			Call string `json:"call"`
		}{Call: c.ID})
		if err != nil {
			return err
		}
		if err := write("event: cancel\ndata: " + string(b) + "\n\n"); err != nil {
			return err
		}
		sentCancels[c.ID] = true
	}
	return nil
}

// streamCalls serves the open calls of a device as server-sent events until
// the device goes away or disconnects.
func (s *Service) streamCalls(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.deviceByToken(w, r)
	if !ok {
		return
	}
	// Subscribe before the first bytes, so that no new call is missed between
	// reading the open ones and waiting for the next.
	sub := s.callsHub().subscribe(dev.ID)
	defer s.callsHub().unsubscribe(sub)
	defer s.streamGone(r, dev)

	found, err := s.touchSeen(r.Context(), dev, true)
	if err != nil {
		slog.ErrorContext(r.Context(), "devices: marking a device seen", "error", err)
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if !found {
		unknownDevice(w)
		return
	}
	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream")
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	write := func(text string) error {
		_ = rc.SetWriteDeadline(time.Now().Add(writeLimit))
		if _, err := w.Write([]byte(text)); err != nil {
			return err
		}
		return rc.Flush()
	}
	if err := write("retry: 3000\n\nevent: ready\ndata: {}\n\n"); err != nil {
		return
	}
	sent := map[string]bool{}
	sentDecisions := map[string]bool{}
	sentCancels := map[string]bool{}
	// sendOpen sends new calls first, then the decisions and cancels of the
	// open agent turns, which a new stream repeats and a live one sends once.
	sendOpen := func() error {
		if err := s.sendCalls(r.Context(), dev, sent, write); err != nil {
			return err
		}
		return s.sendAgentControl(r.Context(), dev, sentDecisions, sentCancels, write)
	}
	if err := sendOpen(); err != nil {
		return
	}
	keep := time.NewTicker(heartbeat)
	defer keep.Stop()
	seen := time.NewTicker(seenEvery)
	defer seen.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keep.C:
			// A removal is also caught here, in case its note was missed.
			exists, err := s.deviceExists(r.Context(), dev.Tenant, dev.ID)
			if err != nil || !exists {
				return
			}
			if err := sendOpen(); err != nil {
				return
			}
			if err := write(": keep\n\n"); err != nil {
				return
			}
		case <-seen.C:
			found, err := s.touchSeen(r.Context(), dev, false)
			if err != nil || !found {
				return
			}
		case _, open := <-sub.c:
			if !open {
				return
			}
			exists, err := s.deviceExists(r.Context(), dev.Tenant, dev.ID)
			if err != nil {
				slog.WarnContext(r.Context(), "devices: checking a device on a note", "error", err)
				return
			}
			if !exists {
				return
			}
			if err := sendOpen(); err != nil {
				return
			}
		}
	}
}

// streamGone tells the pages of the person that this device is no longer
// streaming. The request context is already done, so it uses a fresh one.
func (s *Service) streamGone(r *http.Request, dev linkDevice) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	_ = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM devices.devices WHERE tenant = $1 AND id = $2)`, dev.Tenant, dev.ID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return nil
		}
		return s.signal(ctx, tx, dev.Tenant, dev.Subject)
	})
}

type resultRequest struct {
	Output string `json:"output"`
	Error  string `json:"error"`
}

// postResult stores the result of a call of this device. The first result
// wins; a later one is answered and ignored.
func (s *Service) postResult(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.deviceByToken(w, r)
	if !ok {
		return
	}
	var in resultRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxResultBody))
	if err := dec.Decode(&in); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(w, http.StatusRequestEntityTooLarge, "too_large", "the result is too large")
		} else {
			fail(w, http.StatusBadRequest, "invalid_request", "the body must be JSON with output and error")
		}
		return
	}
	in.Output = strings.ReplaceAll(in.Output, "\x00", "")
	in.Error = strings.ReplaceAll(in.Error, "\x00", "")
	id := r.PathValue("id")
	notFound := false
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		updated, err := s.storeResult(ctx, tx, dev, id, in)
		if err != nil {
			return err
		}
		if updated {
			return nil
		}
		// Nothing was stored: the call may already have its result, or the id
		// may be the bare call id of a call of this device from another run.
		var known bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM devices.calls
			WHERE tenant = $1 AND id = $2 AND device_id = $3)`, dev.Tenant, id, dev.ID).Scan(&known); err != nil {
			return err
		}
		if known || strings.Contains(id, ":") {
			notFound = !known
			return nil
		}
		var other string
		err = tx.QueryRow(ctx, `SELECT id FROM devices.calls
			WHERE tenant = $1 AND device_id = $2 AND call_id = $3 ORDER BY created_at, id LIMIT 1`,
			dev.Tenant, dev.ID, id).Scan(&other)
		if errors.Is(err, pgx.ErrNoRows) {
			notFound = true
			return nil
		}
		if err != nil {
			return err
		}
		_, err = s.storeResult(ctx, tx, dev, other, in)
		return err
	})
	if err != nil {
		slog.ErrorContext(ctx, "devices: storing a result", "error", err)
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if notFound {
		fail(w, http.StatusNotFound, "not_found", "call not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type agentEventsRequest struct {
	Events []module.ExternalEvent `json:"events"`
}

// gapError is the answer when a batch skips a seq: the device resends from
// last+1 it says.
type gapError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Last    int64  `json:"last"`
	} `json:"error"`
}

// postAgentEvents stores the events a device sends for one of its agent
// turns. Events it already sent are ignored, a gap is answered 409 with the
// last seq stored so the device resends from there, and a done or error
// event finishes the turn.
func (s *Service) postAgentEvents(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.deviceByToken(w, r)
	if !ok {
		return
	}
	var in agentEventsRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxResultBody))
	if err := dec.Decode(&in); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(w, http.StatusRequestEntityTooLarge, "too_large", "the events are too large")
		} else {
			fail(w, http.StatusBadRequest, "invalid_request", "the body must be JSON with events")
		}
		return
	}
	if len(in.Events) > 64 {
		fail(w, http.StatusBadRequest, "invalid_request", "at most 64 events may be sent at once")
		return
	}
	for i := range in.Events {
		in.Events[i] = cleanAgentEvent(in.Events[i])
		if err := validateAgentEvent(in.Events[i]); err != nil {
			fail(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	id := r.PathValue("id")
	notFound := false
	gap := false
	var gapLast int64
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var callDevice, kind string
		var doneAt *time.Time
		err := tx.QueryRow(ctx, `SELECT device_id, kind, done_at FROM devices.calls
			WHERE tenant = $1 AND id = $2 FOR UPDATE`, dev.Tenant, id).Scan(&callDevice, &kind, &doneAt)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (callDevice != dev.ID || kind != kindAgent)) {
			notFound = true
			return nil
		}
		if err != nil {
			return err
		}
		if doneAt != nil {
			return nil // later events of a finished turn are ignored
		}
		var last int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) FROM devices.agent_events
			WHERE tenant = $1 AND call_id = $2`, dev.Tenant, id).Scan(&last); err != nil {
			return err
		}
		stored := false
		for _, ev := range in.Events {
			if ev.Seq <= last {
				continue // sent before; a resent batch is safe
			}
			if ev.Seq > last+1 {
				gap = true
				gapLast = last
				break
			}
			if err := insertAgentEventTx(ctx, tx, dev.Tenant, id, ev); err != nil {
				return err
			}
			stored = true
			last = ev.Seq
			if ev.Type == module.ExternalDone || ev.Type == module.ExternalError {
				output, errText := agentResultColumns(ev)
				if _, err := tx.Exec(ctx, `UPDATE devices.calls SET output = $3, error = $4, done_at = now()
					WHERE tenant = $1 AND id = $2 AND done_at IS NULL`, dev.Tenant, id, output, errText); err != nil {
					return err
				}
				if err := notifyDone(ctx, tx, id); err != nil {
					return err
				}
				break // events after the last one are ignored
			}
		}
		if stored {
			return notifyAgentEvent(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		slog.ErrorContext(ctx, "devices: storing agent events", "error", err)
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if notFound {
		fail(w, http.StatusNotFound, "not_found", "call not found")
		return
	}
	if gap {
		var body gapError
		body.Error.Code = "gap"
		body.Error.Message = "events are missing before this one; resend from the last stored seq"
		body.Error.Last = gapLast
		writeJSON(w, http.StatusConflict, body)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// storeResult saves a result only if the call has none, and wakes the tool
// call waiting for it in the same transaction. It reports whether it stored one.
func (s *Service) storeResult(ctx context.Context, tx pgx.Tx, dev linkDevice, id string, in resultRequest) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE devices.calls SET output = $3, error = $4, done_at = now()
		WHERE tenant = $1 AND id = $2 AND device_id = $5 AND done_at IS NULL`,
		dev.Tenant, id, in.Output, in.Error, dev.ID)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	return true, notifyDone(ctx, tx, id)
}
