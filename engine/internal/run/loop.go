package run

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/store"
)

var (
	retryDelays = []time.Duration{time.Second, 4 * time.Second, 15 * time.Second}
	// rateLimitDelay is the wait after retryDelays for a 429 or a 529.
	rateLimitDelay = 30 * time.Second
	// rateLimitBudget bounds the total waiting for a 429 or a 529 on one model
	// call. The wait already spent is checked before another wait is scheduled,
	// so one final step may take the total a little past the budget.
	rateLimitBudget = 3 * time.Minute
	maxRetryAfter   = time.Minute
)

// storePatience is how long a finished step waits for a database outage.
const storePatience = 2 * time.Minute

// errStore marks a step that could not be stored. Nothing more may be written:
// the lease runs out and the run continues from its stored state.
var errStore = errors.New("could not store the step")

func (e *Engine) loop(ctx context.Context, w *worker, s *session, resumed bool) {
	defer func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.working[s.id] == w {
			delete(e.working, s.id)
		}
	}()
	err := e.work(ctx, s, resumed)
	if err == nil {
		return // stored as waiting or settled; s may already belong to the next loop
	}

	cause := context.Cause(ctx)
	leaving := errors.Is(err, errStore) || errors.Is(err, store.ErrConflict) || errors.Is(cause, errHandover)
	if !leaving {
		end := StatusData{Status: Cancelled}
		if !errors.Is(cause, errCancelled) {
			end = StatusData{Failed, describe(err)}
			slog.Warn("run failed", "run", s.id, "code", end.Error.Code, "error", err)
		}
		if err = e.advance(e.ctx, s, s.closing(end)); err == nil {
			return
		}
	}
	slog.Warn("run left this instance", "run", s.id, "error", err, "cause", cause)
	e.forget(s)
	// Streams opened here go on from the stored events. Text of the lost step is void.
	e.publishRetry(s, 1)
}

// failure ends a run with a specific code.
type failure struct{ data Error }

func (f *failure) Error() string { return f.data.Message }

func describe(err error) *Error {
	if f, ok := errors.AsType[*failure](err); ok {
		return &f.data
	}
	if _, ok := errors.AsType[*llm.StatusError](err); ok {
		return &Error{"model_http_error", err.Error()}
	}
	return &Error{"model_error", err.Error()}
}

// work runs turns until the run settles, waits for the caller or fails.
func (e *Engine) work(ctx context.Context, s *session, resumed bool) (err error) {
	defer func() { // one broken run must not take the process down
		if p := recover(); p != nil {
			slog.Error("run panicked", "run", s.id, "panic", p, "stack", string(debug.Stack()))
			err = &failure{Error{"internal", "internal error"}}
		}
	}()
	if s.cfg.External != nil {
		return e.workExternal(ctx, s, resumed)
	}
	for ; ; resumed = false {
		if err := e.runServerTools(ctx, s, resumed); err != nil {
			return err
		}
		waiting := step{drafts: []draft{{StatusEvent, StatusData{Status: Waiting}}}, status: Waiting}
		if s.owed() > 0 { // only the caller can go on
			return e.advance(ctx, s, waiting)
		}
		if held := s.held(); len(held) > 0 {
			if s.nothingNew() { // asking the model again would only make it wait too
				waiting.drain = true
				if err := e.advance(ctx, s, waiting); !errors.Is(err, store.ErrQueued) {
					return err
				}
				continue // something arrived just now
			}
			var drafts []draft
			for _, c := range held {
				drafts = append(drafts, deferral(c))
			}
			if err := e.advance(ctx, s, step{drafts: drafts, status: Running}); err != nil {
				return err
			}
			continue // decisions that wait can be carried out now
		}
		if s.queued > 0 {
			if err := e.advance(ctx, s, step{status: Running, inbox: true}); err != nil {
				return err
			}
			continue // carry out the decisions that came with it
		}
		if err := e.compact(ctx, s); err != nil {
			return err
		}
		if status, err := e.turn(ctx, s); err != nil || status != Running {
			return err
		}
	}
}

// turn calls the model once, stores the answer and returns the new status.
// Unless that is Running, the caller must not touch s any more.
func (e *Engine) turn(ctx context.Context, s *session) (Status, error) {
	start := time.Now()
	// The last allowed turn has to answer instead of calling tools again.
	last := s.turns+1 >= s.cfg.MaxTurns
	reply, err := e.call(ctx, s, llm.Request{
		System: s.cfg.System, Messages: s.messages(len(s.history)), Tools: s.tools, NoTools: last,
	}, func(text string) {
		e.publishDelta(s, text)
	})
	e.flushRelayDelta(s)
	if err != nil {
		return "", err
	}
	used := usage(reply)
	drafts := []draft{{assistantEvent, assistantData{
		Message:      llm.Message{Content: reply.Content, ToolCalls: reply.ToolCalls, Replay: reply.Replay},
		FinishReason: reply.FinishReason, Usage: used, DurationMS: time.Since(start).Milliseconds(),
	}}}
	server, caller, owed := 0, 0, false
	for _, c := range reply.ToolCalls {
		why := s.rejectCall(c)
		if why == "" && s.cfg.need(c) == approval {
			why = s.repeated(c)
		}
		if last {
			why = "Error: the turn limit was reached, so the tool did not run."
		}
		switch {
		case why != "":
			drafts = append(drafts, toolResult(c.ID, why))
		case s.cfg.need(c) == nothing:
			server++
		default:
			caller++
			owed = owed || s.cfg.need(c) == result
		}
	}
	next := StatusData{Status: Running}
	switch {
	case len(reply.ToolCalls) == 0 && len(s.open) > 0:
		next.Status = Waiting // for decisions on deferred calls
	case len(reply.ToolCalls) == 0:
		next.Status = Completed
		if !last && s.goalChecks < maxGoalChecks {
			fb, source, evalUsed := e.checkGoal(ctx, s, reply.Content)
			used.InputTokens += evalUsed.InputTokens
			used.CachedTokens += evalUsed.CachedTokens
			used.OutputTokens += evalUsed.OutputTokens
			if fb != "" {
				drafts = append(drafts, draft{goalCheckEvent, goalCheckData{Feedback: fb, Source: source, Usage: evalUsed}})
				next.Status = Running
			}
		}
	case last:
		next = StatusData{Failed, &Error{"max_turns", "the model kept calling tools on the last allowed turn"}}
	case server == 0 && caller > 0:
		next.Status = Waiting
	}
	if next.Status != Running {
		drafts = append(drafts, draft{StatusEvent, next})
	}
	// Unless it waits for results that only the caller has, what arrived in the
	// meantime may let the run go on.
	err = e.advance(ctx, s, step{drafts: drafts, status: next.Status, used: used, drain: next.Status == Waiting && !owed})
	if errors.Is(err, store.ErrQueued) { // the person wrote something in the meantime, so the run goes on
		return Running, e.advance(ctx, s, step{drafts: drafts[:len(drafts)-1], status: Running, used: used, inbox: true})
	}
	return next.Status, err
}

func usage(r llm.Reply) store.Usage {
	return store.Usage{InputTokens: r.Usage.Input, CachedTokens: r.Usage.Cached, OutputTokens: r.Usage.Output}
}

// advance commits a step of the loop and rides out short database outages,
// because the model answer or the tool effect behind it cannot be had again.
// The first try ignores ctx: the step is done and should be kept.
func (e *Engine) advance(ctx context.Context, s *session, st step) error {
	for start := time.Now(); ; {
		s.mu.Lock()
		err := e.commit(ctx, s, st)
		s.mu.Unlock()
		if err == nil || errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrQueued) {
			return err
		}
		if time.Since(start) > storePatience {
			return fmt.Errorf("%w: %w", errStore, err)
		}
		slog.Warn("storing a step failed, trying again", "run", s.id, "error", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// call streams one request to the run's model, with the effort the run asked
// for in place of the model's own when it names one.
func (e *Engine) call(ctx context.Context, s *session, r llm.Request, onText func(string)) (llm.Reply, error) {
	model := e.Models[s.cfg.Model]
	if s.cfg.Effort != "" {
		model.Effort = s.cfg.Effort
	}
	return e.callModel(ctx, s.cfg.Model, model, r, onText, func(attempt int) {
		e.publishRetry(s, attempt+1)
	})
}

// callModel streams one model request and repeats it after temporary failures.
// Every attempt takes a slot of the model first and gives it back when the
// attempt ends, so the wait before a retry holds no slot. onRetry, when set,
// is told about every retry that follows.
func (e *Engine) callModel(ctx context.Context, name string, model llm.Model, r llm.Request, onText func(string), onRetry func(attempt int)) (llm.Reply, error) {
	var waited time.Duration
	for attempt := 0; ; attempt++ {
		release, err := e.acquire(ctx, name)
		if err != nil {
			return llm.Reply{}, err
		}
		reply, err := e.llm.Stream(ctx, model, r, onText)
		release()
		if err == nil || ctx.Err() != nil {
			return reply, err
		}
		delay, ok := retryDelay(err, attempt, waited)
		if !ok {
			return reply, err
		}
		slog.Warn("model call failed, trying again", "model", name, "attempt", attempt+1, "delay", delay, "error", err)
		if onRetry != nil {
			onRetry(attempt)
		}
		select {
		case <-ctx.Done():
			return llm.Reply{}, ctx.Err()
		case <-time.After(delay):
		}
		waited += delay
	}
}

// retryDelay reports whether a failure may go away and how long to wait.
// Everything but a clear refusal may: network errors, cut streams and
// overload reported mid-stream get the retries in retryDelays. A 429 or a
// 529 may keep coming back, in rateLimitDelay steps after retryDelays, until
// rateLimitBudget has been spent waiting on this call. An overload reported
// inside a stream reaches here as a *llm.StreamError, not a *llm.StatusError,
// so it keeps the three retries like every other non-status failure.
func retryDelay(err error, attempt int, waited time.Duration) (time.Duration, bool) {
	status, ok := errors.AsType[*llm.StatusError](err)
	if !ok {
		if attempt >= len(retryDelays) {
			return 0, false
		}
		delay := retryDelays[attempt]
		return delay + rand.N(delay/2), true
	}
	if status.Code != http.StatusTooManyRequests && status.Code != http.StatusRequestTimeout && status.Code < 500 {
		return 0, false
	}
	// 529 is Anthropic's overloaded status; net/http has no constant for it.
	if rateLimited := status.Code == http.StatusTooManyRequests || status.Code == 529; rateLimited {
		if waited >= rateLimitBudget {
			return 0, false
		}
	} else if attempt >= len(retryDelays) {
		return 0, false
	}
	base := rateLimitDelay
	if attempt < len(retryDelays) {
		base = retryDelays[attempt]
	}
	delay := base + rand.N(base/2)
	if sec, err := strconv.Atoi(status.RetryAfter); err == nil {
		wait := time.Duration(sec) * time.Second
		if wait > maxRetryAfter {
			return 0, false
		}
		return max(delay, wait), true
	}
	return delay, true
}
