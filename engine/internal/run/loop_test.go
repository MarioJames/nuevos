package run

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
)

// useFastRetries shrinks every retry wait and restores the production values
// afterwards, so a test never sleeps for real seconds.
func useFastRetries(t *testing.T) {
	t.Helper()
	oldDelays, oldStep, oldBudget, oldAfter := retryDelays, rateLimitDelay, rateLimitBudget, maxRetryAfter
	retryDelays = []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond}
	rateLimitDelay = 5 * time.Millisecond
	rateLimitBudget = time.Second
	maxRetryAfter = time.Second
	t.Cleanup(func() {
		retryDelays, rateLimitDelay, rateLimitBudget, maxRetryAfter = oldDelays, oldStep, oldBudget, oldAfter
	})
}

// failingServer answers the first failures requests with status (and an
// optional Retry-After header), then streams a one-word success.
func failingServer(t *testing.T, failures int, status int, retryAfter string) (string, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= int32(failures) {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &calls
}

func retryEngine(url string) (*Engine, *session, *Subscription) {
	e := &Engine{
		Options: Options{Models: map[string]llm.Model{"m": {Protocol: llm.Chat{}, BaseURL: url, APIKey: "k", Name: "m"}}},
		llm:     llm.NewClient(),
		hub:     hub{subs: map[string]map[*Subscription]struct{}{}},
	}
	s := &session{id: "run-retry-test", cfg: Config{Model: "m"}}
	return e, s, e.Subscribe(s.id)
}

func retryEvents(sub *Subscription) int {
	n := 0
	for {
		select {
		case ev := <-sub.C:
			if ev.Type == retryEvent {
				n++
			}
		default:
			return n
		}
	}
}

func statusCode(t *testing.T, err error) int {
	t.Helper()
	st, ok := errors.AsType[*llm.StatusError](err)
	if !ok {
		t.Fatalf("err = %T %v, want *llm.StatusError", err, err)
	}
	return st.Code
}

// A 429 that clears on the sixth attempt (after the old three retries were
// spent) still succeeds.
func TestCallRateLimitClearsOnSixthAttempt(t *testing.T) {
	useFastRetries(t)
	url, calls := failingServer(t, 5, http.StatusTooManyRequests, "")
	e, s, sub := retryEngine(url)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := e.call(ctx, s, llm.Request{}, func(string) {})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if reply.Content != "ok" {
		t.Errorf("content = %q, want ok", reply.Content)
	}
	if got := calls.Load(); got != 6 {
		t.Errorf("model calls = %d, want 6", got)
	}
	if got := retryEvents(sub); got != 5 {
		t.Errorf("retry events = %d, want 5", got)
	}
}

// A 429 that never clears fails once the waiting budget is spent, returning
// the 429 error, after more retries than the old three.
func TestCallRateLimitNeverClears(t *testing.T) {
	useFastRetries(t)
	rateLimitBudget = 20 * time.Millisecond
	url, calls := failingServer(t, 1<<30, http.StatusTooManyRequests, "")
	e, s, sub := retryEngine(url)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	_, err := e.call(ctx, s, llm.Request{}, func(string) {})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("call succeeded, want the 429 error")
	}
	if code := statusCode(t, err); code != http.StatusTooManyRequests {
		t.Errorf("code = %d, want 429", code)
	}
	if got := calls.Load(); got < 6 {
		t.Errorf("model calls = %d, want at least 6 (past the old three retries)", got)
	}
	if elapsed < 15*time.Millisecond {
		t.Errorf("elapsed = %v, want at least the 20ms waiting budget (minus slack)", elapsed)
	}
	if retries, got := retryEvents(sub), calls.Load(); int32(retries) != got-1 {
		t.Errorf("retry events = %d, want one per retry (%d calls)", retries, got)
	}
}

// A 500 is not a rate limit: it keeps exactly three retries.
func TestCallServerErrorKeepsThreeRetries(t *testing.T) {
	useFastRetries(t)
	url, calls := failingServer(t, 1<<30, http.StatusInternalServerError, "")
	e, s, sub := retryEngine(url)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := e.call(ctx, s, llm.Request{}, func(string) {})
	if err == nil {
		t.Fatal("call succeeded, want the 500 error")
	}
	if code := statusCode(t, err); code != http.StatusInternalServerError {
		t.Errorf("code = %d, want 500", code)
	}
	if got := calls.Load(); got != 4 {
		t.Errorf("model calls = %d, want 4 (one try, three retries)", got)
	}
	if got := retryEvents(sub); got != 3 {
		t.Errorf("retry events = %d, want 3", got)
	}
}

// A Retry-After above maxRetryAfter still fails at once, with no retry.
func TestCallRetryAfterAboveMaxFailsAtOnce(t *testing.T) {
	useFastRetries(t) // maxRetryAfter is one second here
	url, calls := failingServer(t, 1<<30, http.StatusTooManyRequests, "2")
	e, s, sub := retryEngine(url)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	_, err := e.call(ctx, s, llm.Request{}, func(string) {})
	if err == nil {
		t.Fatal("call succeeded, want the 429 error")
	}
	if code := statusCode(t, err); code != http.StatusTooManyRequests {
		t.Errorf("code = %d, want 429", code)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("model calls = %d, want 1", got)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("elapsed = %v, want an immediate failure", elapsed)
	}
	if got := retryEvents(sub); got != 0 {
		t.Errorf("retry events = %d, want 0", got)
	}
}

// Cancelling during a rate-limit wait ends the call at once.
func TestCallCancelDuringRateLimitWait(t *testing.T) {
	useFastRetries(t)
	retryDelays = []time.Duration{10 * time.Second, 10 * time.Second, 10 * time.Second}
	url, calls := failingServer(t, 1<<30, http.StatusTooManyRequests, "")
	e, s, _ := retryEngine(url)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := e.call(ctx, s, llm.Request{}, func(string) {})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("elapsed = %v, want an immediate stop", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("model calls = %d, want 1", got)
	}
}

func TestRetryDelay(t *testing.T) {
	useFastRetries(t) // step 5ms, budget 1s, max Retry-After 1s
	plain := errors.New("connection reset")
	streamed := &llm.StreamError{Body: `{"type":"error","error":{"type":"rate_limit_error"}}`}
	cases := []struct {
		name    string
		err     error
		attempt int
		waited  time.Duration
		wantOK  bool
		atLeast time.Duration
	}{
		{"429 first retry", &llm.StatusError{Code: 429}, 0, 0, true, time.Millisecond},
		{"429 past the old retries", &llm.StatusError{Code: 429}, 10, 0, true, 5 * time.Millisecond},
		{"529 past the old retries", &llm.StatusError{Code: 529}, 10, 0, true, 5 * time.Millisecond},
		{"429 budget spent", &llm.StatusError{Code: 429}, 10, time.Second, false, 0},
		{"529 budget spent", &llm.StatusError{Code: 529}, 10, 2 * time.Second, false, 0},
		{"500 third retry", &llm.StatusError{Code: 500}, 2, 0, true, 0},
		{"500 no fourth retry", &llm.StatusError{Code: 500}, 3, 0, false, 0},
		{"408 no fourth retry", &llm.StatusError{Code: 408}, 3, 0, false, 0},
		{"400 refused at once", &llm.StatusError{Code: 400}, 0, 0, false, 0},
		{"network error third retry", plain, 2, 0, true, 0},
		{"network error no fourth retry", plain, 3, 0, false, 0},
		{"in-stream rate limit third retry", streamed, 2, 0, true, 0},
		{"in-stream rate limit no fourth retry", streamed, 3, 0, false, 0},
		{"429 retry-after within max", &llm.StatusError{Code: 429, RetryAfter: "1"}, 0, 0, true, time.Second},
		{"429 retry-after above max", &llm.StatusError{Code: 429, RetryAfter: "2"}, 0, 0, false, 0},
		{"500 retry-after above max", &llm.StatusError{Code: 500, RetryAfter: "2"}, 0, 0, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			delay, ok := retryDelay(tc.err, tc.attempt, tc.waited)
			if ok != tc.wantOK {
				t.Fatalf("retryDelay(%v, %d, %v) ok = %v, want %v (delay %v)", tc.err, tc.attempt, tc.waited, ok, tc.wantOK, delay)
			}
			if ok && delay < tc.atLeast {
				t.Errorf("delay = %v, want at least %v", delay, tc.atLeast)
			}
			if !ok && delay != 0 {
				t.Errorf("delay = %v, want 0 when not retrying", delay)
			}
		})
	}
}
