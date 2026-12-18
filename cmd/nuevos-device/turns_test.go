package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeProgram struct {
	runFn func(ctx context.Context, turn agentTurn, dir string, emit func(agentEvent), decide <-chan agentDecision)
}

func (f fakeProgram) run(ctx context.Context, turn agentTurn, dir string, emit func(agentEvent), decide <-chan agentDecision) {
	f.runFn(ctx, turn, dir, emit, decide)
}

func registerFakeProgram(t *testing.T, name string, prog agentProgram) {
	t.Helper()
	old, had := agentPrograms[name]
	agentPrograms[name] = prog
	t.Cleanup(func() {
		if had {
			agentPrograms[name] = old
		} else {
			delete(agentPrograms, name)
		}
	})
}

// turnEventLog records what the fake server accepted, per call.
type turnEventLog struct {
	mu         sync.Mutex
	calls      map[string][]agentEvent
	seen       map[string]map[int64]bool
	batchSizes []int
	batchBytes []int
	attempts   int
	firstSeqs  []int64
}

func newTurnEventLog() *turnEventLog {
	return &turnEventLog{calls: map[string][]agentEvent{}, seen: map[string]map[int64]bool{}}
}

func (l *turnEventLog) record(call string, batch []agentEvent, bodyLen int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts++
	l.batchSizes = append(l.batchSizes, len(batch))
	l.batchBytes = append(l.batchBytes, bodyLen)
	if len(batch) > 0 {
		l.firstSeqs = append(l.firstSeqs, batch[0].Seq)
	}
	if l.seen[call] == nil {
		l.seen[call] = map[int64]bool{}
	}
	for _, ev := range batch {
		if !l.seen[call][ev.Seq] {
			l.seen[call][ev.Seq] = true
			l.calls[call] = append(l.calls[call], ev)
		}
	}
}

func (l *turnEventLog) events(call string) []agentEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]agentEvent(nil), l.calls[call]...)
}

func (l *turnEventLog) final(call string) (agentEvent, bool) {
	for _, ev := range l.events(call) {
		if ev.Type == "done" || ev.Type == "error" {
			return ev, true
		}
	}
	return agentEvent{}, false
}

func (l *turnEventLog) waitFor(t *testing.T, call string, what string, pred func([]agentEvent) bool) []agentEvent {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		evs := l.events(call)
		if pred(evs) {
			return evs
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s on %s; events: %+v", what, call, l.events(call))
	return nil
}

func (l *turnEventLog) stats() (attempts int, sizes, bytes []int, firsts []int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.attempts, append([]int(nil), l.batchSizes...), append([]int(nil), l.batchBytes...), append([]int64(nil), l.firstSeqs...)
}

// eventsServer answers the events endpoint by recording every batch and
// accepting it with 204.
func eventsServer(t *testing.T, log *turnEventLog) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Device tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/v1/devices/link/calls/")
		call := strings.TrimSuffix(rest, "/events")
		body, _ := io.ReadAll(r.Body)
		var payload eventsBody
		if err := json.Unmarshal(body, &payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		log.record(call, payload.Events, len(body))
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTestTurns(t *testing.T, server string) (*agentTurns, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	tm := &agentTurns{
		httpClient:    &http.Client{},
		server:        server,
		token:         "tok",
		postCtx:       ctx,
		log:           func(format string, args ...any) {},
		flushInterval: 10 * time.Millisecond,
		baseBackoff:   5 * time.Millisecond,
		maxBackoff:    20 * time.Millisecond,
		running:       map[string]*runningTurn{},
		seen:          newSeenCalls(),
	}
	t.Cleanup(func() {
		cancel()
		done := make(chan struct{})
		go func() { tm.wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Errorf("turns did not stop after cancel")
		}
	})
	return tm, cancel
}

func TestTurnsBatchingSeqAndDone(t *testing.T) {
	log := newTurnEventLog()
	srv := eventsServer(t, log)
	registerFakeProgram(t, "fake-many", fakeProgram{runFn: func(_ context.Context, _ agentTurn, _ string, emit func(agentEvent), _ <-chan agentDecision) {
		emit(agentEvent{Type: "session", Session: "s1"})
		for i := 0; i < 150; i++ {
			emit(agentEvent{Type: "text", Text: fmt.Sprintf("piece %d", i)})
		}
		emit(agentEvent{Type: "done", Text: "all", InputTokens: 3, CachedTokens: 2, OutputTokens: 4})
	}})
	tm, _ := newTestTurns(t, srv.URL)
	tm.start(context.Background(), "call-many", mustJSON(agentTurn{Program: "fake-many", Dir: t.TempDir(), Auth: "subscription"}))
	evs := log.waitFor(t, "call-many", "done", func(evs []agentEvent) bool {
		_, ok := log.final("call-many")
		return ok
	})
	if len(evs) != 152 {
		t.Fatalf("events = %d, want 152 (session + 150 text + done)", len(evs))
	}
	for i, ev := range evs {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d, want %d", i, ev.Seq, i+1)
		}
	}
	_, sizes, bytesLens, _ := log.stats()
	if len(sizes) < 3 {
		t.Fatalf("batches = %d, want at least 3 for 152 events", len(sizes))
	}
	for i := range sizes {
		if sizes[i] > 64 {
			t.Errorf("batch %d has %d events, want at most 64", i, sizes[i])
		}
		if bytesLens[i] > turnMaxBytes+1024 {
			t.Errorf("batch %d is %d bytes, want at most %d", i, bytesLens[i], turnMaxBytes)
		}
	}
	last := evs[len(evs)-1]
	if last.Type != "done" || last.Text != "all" || last.InputTokens != 3 || last.CachedTokens != 2 || last.OutputTokens != 4 {
		t.Errorf("final event = %+v", last)
	}
}

func TestTurnsBatchByteLimit(t *testing.T) {
	log := newTurnEventLog()
	srv := eventsServer(t, log)
	registerFakeProgram(t, "fake-big", fakeProgram{runFn: func(_ context.Context, _ agentTurn, _ string, emit func(agentEvent), _ <-chan agentDecision) {
		for i := 0; i < 3; i++ {
			emit(agentEvent{Type: "text", Text: strings.Repeat("x", 100<<10)})
		}
		emit(agentEvent{Type: "done", Text: "ok"})
	}})
	tm, _ := newTestTurns(t, srv.URL)
	tm.start(context.Background(), "call-big", mustJSON(agentTurn{Program: "fake-big", Dir: t.TempDir()}))
	log.waitFor(t, "call-big", "done", func(evs []agentEvent) bool {
		_, ok := log.final("call-big")
		return ok
	})
	_, sizes, bytesLens, _ := log.stats()
	if len(sizes) < 2 {
		t.Fatalf("batches = %d, want at least 2 for 300 KiB of text", len(sizes))
	}
	for i := range bytesLens {
		if bytesLens[i] > turnMaxBytes+1024 {
			t.Errorf("batch %d is %d bytes, want at most about %d", i, bytesLens[i], turnMaxBytes)
		}
	}
}

func TestTurnsGapResend(t *testing.T) {
	log := newTurnEventLog()
	var mu sync.Mutex
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload eventsBody
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		posts++
		n := posts
		mu.Unlock()
		if n == 1 {
			// Pretend the server already holds seq 1 and 2.
			log.record("call-gap", []agentEvent{
				{Seq: 1, Type: "text", Text: "old"},
				{Seq: 2, Type: "text", Text: "old"},
			}, len(body))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":{"code":"gap","message":"gap","last":2}}`)
			return
		}
		log.record("call-gap", payload.Events, len(body))
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	registerFakeProgram(t, "fake-gap", fakeProgram{runFn: func(_ context.Context, _ agentTurn, _ string, emit func(agentEvent), _ <-chan agentDecision) {
		for i := 0; i < 5; i++ {
			emit(agentEvent{Type: "text", Text: fmt.Sprintf("t%d", i+1)})
		}
		emit(agentEvent{Type: "done", Text: "ok"})
	}})
	tm, _ := newTestTurns(t, srv.URL)
	tm.start(context.Background(), "call-gap", mustJSON(agentTurn{Program: "fake-gap", Dir: t.TempDir()}))
	evs := log.waitFor(t, "call-gap", "done", func(evs []agentEvent) bool {
		_, ok := log.final("call-gap")
		return ok
	})
	for i, ev := range evs {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d seq = %d, want %d (all: %+v)", i, ev.Seq, i+1, evs)
		}
	}
	_, _, _, firsts := log.stats()
	if len(firsts) < 2 || firsts[1] != 3 {
		t.Errorf("batch first seqs = %v, want the resend to start at 3", firsts)
	}
}

func TestTurnsRetryOn5xx(t *testing.T) {
	log := newTurnEventLog()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload eventsBody
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		rest := strings.TrimPrefix(r.URL.Path, "/v1/devices/link/calls/")
		call := strings.TrimSuffix(rest, "/events")
		if posts.Add(1) <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		log.record(call, payload.Events, len(body))
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	registerFakeProgram(t, "fake-retry", fakeProgram{runFn: func(_ context.Context, _ agentTurn, _ string, emit func(agentEvent), _ <-chan agentDecision) {
		emit(agentEvent{Type: "text", Text: "hi"})
		emit(agentEvent{Type: "done", Text: "ok"})
	}})
	tm, _ := newTestTurns(t, srv.URL)
	tm.start(context.Background(), "call-retry", mustJSON(agentTurn{Program: "fake-retry", Dir: t.TempDir()}))
	log.waitFor(t, "call-retry", "done", func(evs []agentEvent) bool {
		_, ok := log.final("call-retry")
		return ok
	})
	if n := posts.Load(); n < 3 {
		t.Errorf("posts = %d, want at least 3 (two 500s then a success)", n)
	}
}

func TestTurnsDecisionRouting(t *testing.T) {
	log := newTurnEventLog()
	srv := eventsServer(t, log)
	release := make(chan struct{})
	registerFakeProgram(t, "fake-ask", fakeProgram{runFn: func(ctx context.Context, _ agentTurn, _ string, emit func(agentEvent), decide <-chan agentDecision) {
		emit(agentEvent{Type: "permission", ID: "tu1", Name: "Write", Input: `{"file_path":"a.txt"}`, Request: "r1"})
		select {
		case d := <-decide:
			emit(agentEvent{Type: "text", Text: fmt.Sprintf("allowed=%v request=%s", d.Allow, d.Request)})
		case <-ctx.Done():
			emit(agentEvent{Type: "error", Code: "cancelled"})
			return
		case <-release:
			emit(agentEvent{Type: "error", Code: "failed", Message: "no decision"})
			return
		}
		emit(agentEvent{Type: "done", Text: "ok"})
	}})
	tm, _ := newTestTurns(t, srv.URL)
	defer close(release)
	// Decisions for turns that are not running here are ignored.
	tm.decide("nope", agentDecision{Request: "r1", Allow: true})
	tm.cancel("nope")
	tm.start(context.Background(), "call-ask", mustJSON(agentTurn{Program: "fake-ask", Dir: t.TempDir(), Ask: true}))
	log.waitFor(t, "call-ask", "permission", func(evs []agentEvent) bool {
		for _, ev := range evs {
			if ev.Type == "permission" {
				return true
			}
		}
		return false
	})
	tm.decide("call-ask", agentDecision{Request: "r1", Allow: true})
	evs := log.waitFor(t, "call-ask", "done", func(evs []agentEvent) bool {
		_, ok := log.final("call-ask")
		return ok
	})
	found := false
	for _, ev := range evs {
		if ev.Type == "text" && strings.Contains(ev.Text, "allowed=true") {
			found = true
		}
	}
	if !found {
		t.Errorf("no decided text event in %+v", evs)
	}
}

func TestTurnsCancel(t *testing.T) {
	log := newTurnEventLog()
	srv := eventsServer(t, log)
	registerFakeProgram(t, "fake-block", fakeProgram{runFn: func(ctx context.Context, _ agentTurn, _ string, emit func(agentEvent), _ <-chan agentDecision) {
		emit(agentEvent{Type: "session", Session: "s"})
		<-ctx.Done()
		emit(agentEvent{Type: "error", Code: "cancelled", Message: "cancelled"})
	}})
	tm, _ := newTestTurns(t, srv.URL)
	tm.start(context.Background(), "call-cancel", mustJSON(agentTurn{Program: "fake-block", Dir: t.TempDir()}))
	log.waitFor(t, "call-cancel", "session", func(evs []agentEvent) bool { return len(evs) > 0 })
	tm.cancel("call-cancel")
	evs := log.waitFor(t, "call-cancel", "cancelled", func(evs []agentEvent) bool {
		_, ok := log.final("call-cancel")
		return ok
	})
	last := evs[len(evs)-1]
	if last.Type != "error" || last.Code != "cancelled" {
		t.Errorf("final event = %+v, want cancelled error", last)
	}
}

func TestTurnsNoDoubleStart(t *testing.T) {
	log := newTurnEventLog()
	srv := eventsServer(t, log)
	var starts atomic.Int32
	release := make(chan struct{})
	registerFakeProgram(t, "fake-once", fakeProgram{runFn: func(ctx context.Context, _ agentTurn, _ string, emit func(agentEvent), _ <-chan agentDecision) {
		starts.Add(1)
		emit(agentEvent{Type: "session", Session: "s"})
		select {
		case <-release:
			emit(agentEvent{Type: "done", Text: "ok"})
		case <-ctx.Done():
			emit(agentEvent{Type: "error", Code: "cancelled"})
		}
	}})
	tm, _ := newTestTurns(t, srv.URL)
	input := mustJSON(agentTurn{Program: "fake-once", Dir: t.TempDir()})
	tm.start(context.Background(), "call-once", input)
	tm.start(context.Background(), "call-once", input)
	time.Sleep(200 * time.Millisecond)
	if n := starts.Load(); n != 1 {
		t.Fatalf("starts = %d, want 1", n)
	}
	close(release)
	log.waitFor(t, "call-once", "done", func(evs []agentEvent) bool {
		_, ok := log.final("call-once")
		return ok
	})
	// Even after it finished, the same call id is never started again here.
	tm.start(context.Background(), "call-once", input)
	time.Sleep(200 * time.Millisecond)
	if n := starts.Load(); n != 1 {
		t.Errorf("starts after finish = %d, want 1", n)
	}
}

func TestTurnsUnknownProgramAndBadDir(t *testing.T) {
	log := newTurnEventLog()
	srv := eventsServer(t, log)
	var runs atomic.Int32
	registerFakeProgram(t, "fake-dir", fakeProgram{runFn: func(_ context.Context, _ agentTurn, _ string, emit func(agentEvent), _ <-chan agentDecision) {
		runs.Add(1)
		emit(agentEvent{Type: "done", Text: "ok"})
	}})
	tm, _ := newTestTurns(t, srv.URL)

	tm.start(context.Background(), "call-unknown", mustJSON(agentTurn{Program: "no-such-program", Dir: t.TempDir()}))
	evs := log.waitFor(t, "call-unknown", "not_installed", func(evs []agentEvent) bool {
		_, ok := log.final("call-unknown")
		return ok
	})
	if evs[0].Code != "not_installed" || !strings.Contains(evs[0].Message, "no-such-program") {
		t.Errorf("unknown program event = %+v", evs[0])
	}

	for name, dir := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "does-not-exist"),
		"file":    filepath.Join(t.TempDir(), "a-file"),
	} {
		if name == "file" {
			if err := os.WriteFile(dir, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		call := "call-bad-" + name
		tm.start(context.Background(), call, mustJSON(agentTurn{Program: "fake-dir", Dir: dir}))
		evs := log.waitFor(t, call, "bad_dir", func(evs []agentEvent) bool {
			_, ok := log.final(call)
			return ok
		})
		if evs[0].Code != "bad_dir" {
			t.Errorf("%s dir event = %+v, want bad_dir", name, evs[0])
		}
	}
	if n := runs.Load(); n != 0 {
		t.Errorf("program ran %d times for a bad dir, want 0", n)
	}
}

// TestServeAgentTurnAcrossReconnect drives a whole agent call through the
// stream: the program starts, the stream drops and resends the call, a
// decision and a cancel arrive on the new stream, and the turn ends
// cancelled without ever starting twice.
func TestServeAgentTurnAcrossReconnect(t *testing.T) {
	log := newTurnEventLog()
	var starts atomic.Int32
	started := make(chan struct{}, 1)
	registerFakeProgram(t, "fake-stream", fakeProgram{runFn: func(ctx context.Context, _ agentTurn, _ string, emit func(agentEvent), decide <-chan agentDecision) {
		starts.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		emit(agentEvent{Type: "session", Session: "s"})
		for {
			select {
			case d := <-decide:
				emit(agentEvent{Type: "text", Text: fmt.Sprintf("decided allow=%v", d.Allow)})
			case <-ctx.Done():
				emit(agentEvent{Type: "error", Code: "cancelled"})
				return
			}
		}
	}})

	turnInput := agentTurn{Program: "fake-stream", Dir: t.TempDir(), Message: "hi", Ask: true, Auth: "subscription"}
	call := mustCall(t, "turn-1", "agent", turnInput)
	var conns atomic.Int32
	// The second connection resends the call, answers a decision, and waits
	// for the test to ask for a cancel on that same stream.
	cancelStream := make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/devices/link/calls", func(w http.ResponseWriter, r *http.Request) {
		n := conns.Add(1)
		streamHeaders(w)
		writeEvent(w, "ready", "{}")
		writeEvent(w, "call", string(mustJSON(call)))
		if n == 1 {
			select {
			case <-started:
			case <-r.Context().Done():
				return
			}
			return // Drop the stream; the client reconnects and we resend.
		}
		writeEvent(w, "call", string(mustJSON(call)))
		writeEvent(w, "decision", `{"call":"turn-1","request":"r9","allow":true}`)
		select {
		case <-cancelStream:
			writeEvent(w, "cancel", `{"call":"turn-1"}`)
		case <-r.Context().Done():
			return
		}
		<-r.Context().Done()
	})
	mux.HandleFunc("/v1/devices/link/calls/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/v1/devices/link/calls/")
		id := strings.TrimSuffix(rest, "/events")
		var payload eventsBody
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		log.record(id, payload.Events, len(body))
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := newClient(deviceConfig{Server: srv.URL, Device: "d_test", Token: "tok"}, &syncBuffer{}, &syncBuffer{})
	c.baseBackoff = 10 * time.Millisecond
	c.maxBackoff = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.serve(ctx) }()

	log.waitFor(t, "turn-1", "decided text", func(evs []agentEvent) bool {
		for _, ev := range evs {
			if ev.Type == "text" && strings.Contains(ev.Text, "decided allow=true") {
				return true
			}
		}
		return false
	})
	cancelStream <- struct{}{}
	evs := log.waitFor(t, "turn-1", "cancelled", func(evs []agentEvent) bool {
		_, ok := log.final("turn-1")
		return ok
	})
	last := evs[len(evs)-1]
	if last.Type != "error" || last.Code != "cancelled" {
		t.Errorf("final event = %+v, want cancelled", last)
	}
	if n := starts.Load(); n != 1 {
		t.Errorf("starts = %d, want 1 (no double start after reconnect)", n)
	}
	if serverURL != srv.URL {
		t.Errorf("serverURL = %q, want %q", serverURL, srv.URL)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve error = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
}
