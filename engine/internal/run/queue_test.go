package run

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
)

func writeOK(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
	_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// blockingModel holds every request open until release is called and counts
// how many requests were in flight at the same time.
type blockingModel struct {
	url      string
	release  func()
	inFlight *atomic.Int32
	maxSeen  *atomic.Int32
	calls    *atomic.Int32
}

func blockingModelServer(t *testing.T) *blockingModel {
	t.Helper()
	m := &blockingModel{inFlight: &atomic.Int32{}, maxSeen: &atomic.Int32{}, calls: &atomic.Int32{}}
	released := make(chan struct{})
	var once sync.Once
	m.release = func() { once.Do(func() { close(released) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.calls.Add(1)
		cur := m.inFlight.Add(1)
		for {
			seen := m.maxSeen.Load()
			if cur <= seen || m.maxSeen.CompareAndSwap(seen, cur) {
				break
			}
		}
		defer m.inFlight.Add(-1)
		<-released
		writeOK(w)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(m.release) // runs before srv.Close, on failure too
	m.url = srv.URL
	return m
}

func queueEngine(url string, limit int) *Engine {
	e := &Engine{
		Options: Options{Models: map[string]llm.Model{"m": {Protocol: llm.Chat{}, BaseURL: url, APIKey: "k", Name: "m", MaxConcurrent: limit}}},
		llm:     llm.NewClient(),
		hub:     hub{subs: map[string]map[*Subscription]struct{}{}},
	}
	if limit > 0 {
		e.slots = map[string]chan struct{}{"m": make(chan struct{}, limit)}
	}
	return e
}

type callResult struct {
	reply llm.Reply
	err   error
}

func callAsync(e *Engine, ctx context.Context, id string) chan callResult {
	done := make(chan callResult, 1)
	s := &session{id: id, cfg: Config{Model: "m"}}
	go func() {
		reply, err := e.call(ctx, s, llm.Request{}, func(string) {})
		done <- callResult{reply, err}
	}()
	return done
}

func collect(t *testing.T, what string, done chan callResult) callResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return callResult{}
	}
}

func slotCount(e *Engine, name string) int {
	return len(e.slots[name])
}

// With a limit of 3, twenty calls at once never run more than three at the
// model, and every call finishes.
func TestCallQueueLimitsConcurrent(t *testing.T) {
	model := blockingModelServer(t)
	e := queueEngine(model.url, 3)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const calls = 20
	results := make([]chan callResult, calls)
	for i := range results {
		results[i] = callAsync(e, ctx, "run-queue-"+string(rune('a'+i)))
	}
	waitFor(t, "three requests in flight", func() bool { return model.inFlight.Load() == 3 })
	time.Sleep(50 * time.Millisecond) // a fourth must not start, however long the others take
	if got := model.inFlight.Load(); got != 3 {
		t.Fatalf("in flight = %d, want 3", got)
	}
	if got := model.calls.Load(); got != 3 {
		t.Fatalf("requests at the model = %d, want 3", got)
	}
	model.release()
	for i, done := range results {
		r := collect(t, "queued call", done)
		if r.err != nil {
			t.Errorf("call %d: %v", i, r.err)
		} else if r.reply.Content != "ok" {
			t.Errorf("call %d: content = %q, want ok", i, r.reply.Content)
		}
	}
	if got := model.maxSeen.Load(); got != 3 {
		t.Errorf("max in flight = %d, want 3", got)
	}
	if got := model.calls.Load(); got != calls {
		t.Errorf("requests at the model = %d, want %d", got, calls)
	}
	if got := slotCount(e, "m"); got != 0 {
		t.Errorf("slots taken = %d, want 0", got)
	}
}

// A limit of 0 lets every call through at once, as before.
func TestCallQueueNoLimit(t *testing.T) {
	model := blockingModelServer(t)
	e := queueEngine(model.url, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const calls = 20
	results := make([]chan callResult, calls)
	for i := range results {
		results[i] = callAsync(e, ctx, "run-free-"+string(rune('a'+i)))
	}
	waitFor(t, "all requests in flight", func() bool { return model.inFlight.Load() == calls })
	model.release()
	for i, done := range results {
		if r := collect(t, "unlimited call", done); r.err != nil {
			t.Errorf("call %d: %v", i, r.err)
		}
	}
	if got := model.maxSeen.Load(); got != calls {
		t.Errorf("max in flight = %d, want %d", got, calls)
	}
}

// A call waiting for a slot ends at once when its context ends, never reaches
// the model, and leaves the slot count right for the calls after it.
func TestCallQueueWaitingCancelled(t *testing.T) {
	model := blockingModelServer(t)
	e := queueEngine(model.url, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	first := callAsync(e, ctx, "run-queue-first")
	waitFor(t, "first request in flight", func() bool { return model.inFlight.Load() == 1 })

	waitCtx, stopWaiting := context.WithCancel(ctx)
	defer stopWaiting()
	second := callAsync(e, waitCtx, "run-queue-second")
	time.Sleep(50 * time.Millisecond) // let the second call block on acquire
	if got := model.calls.Load(); got != 1 {
		t.Fatalf("requests at the model = %d, want 1 (the waiter has not got there)", got)
	}
	start := time.Now()
	stopWaiting()
	r := collect(t, "cancelled waiter", second)
	if !errors.Is(r.err, context.Canceled) {
		t.Fatalf("waiter err = %v, want context.Canceled", r.err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("waiter took %v to stop, want an immediate stop", elapsed)
	}
	if got := model.calls.Load(); got != 1 {
		t.Fatalf("requests at the model = %d, want 1 (the waiter never got there)", got)
	}
	if got := slotCount(e, "m"); got != 1 {
		t.Fatalf("slots taken = %d, want 1", got)
	}

	model.release()
	if r := collect(t, "first call", first); r.err != nil {
		t.Fatalf("first call: %v", r.err)
	}
	if r := collect(t, "call after the cancelled waiter", callAsync(e, ctx, "run-queue-third")); r.err != nil {
		t.Fatalf("call after the cancelled waiter: %v", r.err)
	}
	if got := slotCount(e, "m"); got != 0 {
		t.Errorf("slots taken = %d, want 0", got)
	}
}

// A retry after a 429 waits without holding its slot: another call of the
// same model gets through while the first one is still waiting to retry.
func TestCallQueueRetryFreesSlot(t *testing.T) {
	useFastRetries(t)
	retryDelays = []time.Duration{300 * time.Millisecond, 300 * time.Millisecond, 300 * time.Millisecond}
	var calls atomic.Int32
	secondAtModel := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":"slow down"}`)
		case 2:
			secondAtModel <- struct{}{}
			writeOK(w)
		default:
			writeOK(w)
		}
	}))
	t.Cleanup(srv.Close)

	e := queueEngine(srv.URL, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	first := callAsync(e, ctx, "run-queue-retry")
	waitFor(t, "first attempt at the model", func() bool { return calls.Load() >= 1 })
	// The first attempt is refused and its retry wait (300ms and more) has
	// begun; the second call must still reach the model and finish first.
	second := callAsync(e, ctx, "run-queue-after-429")
	select {
	case <-secondAtModel:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("second call did not reach the model while the first waited to retry")
	}
	if r := collect(t, "second call", second); r.err != nil {
		t.Fatalf("second call: %v", r.err)
	}
	if r := collect(t, "retrying call", first); r.err != nil {
		t.Fatalf("retrying call: %v", r.err)
	} else if r.reply.Content != "ok" {
		t.Errorf("retrying call: content = %q, want ok", r.reply.Content)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("requests at the model = %d, want 3", got)
	}
}
