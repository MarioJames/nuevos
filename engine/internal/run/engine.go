// Package run executes agent runs. A run stays in memory while it works, and
// every step is appended to the store before the next one starts.
package run

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/relay"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

const (
	writeTimeout = 10 * time.Second
	// cacheTTL keeps a run that waits for tool results in memory, so the loop
	// goes on without a reload. Settled runs are dropped at once.
	cacheTTL   = 5 * time.Minute
	renewEvery = store.Lease / 3
	pollCancel = 500 * time.Millisecond
	claimLimit = 20
)

// StateError means the run cannot accept this input in its current state.
type StateError struct{ msg string }

func (e *StateError) Error() string { return e.msg }

var (
	ErrClosing = errors.New("server is shutting down")

	// Causes that stop a working run.
	errCancelled = errors.New("run was cancelled")
	errHandover  = errors.New("run was handed over to another instance")
)

type Options struct {
	Models    map[string]llm.Model
	Default   string // the model of a run that names none
	Small     string // the model for short requests and history summaries; "" means the default model for short requests and the run's own model for summaries
	GoalCheck string // default completion guard mode: "", "auto", "always" or "off"
	Toolsets  map[string]module.Toolset
	// Rights looks up what the person behind a run may do now.
	Rights func(context.Context, server.Identity) (*server.Rights, error)
	// Publish records a fact of the engine for the modules that receive it.
	Publish module.Publish
	// Offers holds the services of the modules, such as module.External.
	Offers *module.Offers
}

// worker identifies one loop. A run can wait and start its next loop before the
// previous one has returned, so the run ID alone is not enough.
type worker struct{ stop context.CancelCauseFunc }

type Engine struct {
	Options
	id     string // identifies this process as a lease owner
	store  *store.Store
	relay  *relay.Relay // live events to and from the other instances
	llm    *llm.Client
	hub    hub
	ctx    context.Context
	cancel context.CancelCauseFunc

	mu       sync.Mutex
	slots    map[string]chan struct{} // concurrent requests per model, in this process
	sessions map[string]*session      // running or waiting here
	working  map[string]*worker       // leased by this process
	closing  bool
	active   sync.WaitGroup

	// relayForFn and relayUsageFn replace relayFor and relayUsage in tests.
	relayForFn   func(ctx context.Context, runID string, cfg Config) (*module.ExternalRelay, error)
	relayUsageFn func(ctx context.Context, runID string) (store.Usage, error)
}

func NewEngine(st *store.Store, opts Options) *Engine {
	sets := map[string]module.Toolset{Own: own{}}
	maps.Copy(sets, opts.Toolsets)
	opts.Toolsets = sets
	slots := map[string]chan struct{}{}
	for name, m := range opts.Models {
		if m.MaxConcurrent > 0 {
			slots[name] = make(chan struct{}, m.MaxConcurrent)
		}
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	e := &Engine{
		Options: opts, id: rand.Text(), store: st, relay: relay.New(st.Pool()), llm: llm.NewClient(), ctx: ctx, cancel: cancel,
		hub:      hub{subs: map[string]map[*Subscription]struct{}{}},
		slots:    slots,
		sessions: map[string]*session{},
		working:  map[string]*worker{},
	}
	go e.relay.Run(ctx)
	go e.every(renewEvery, e.renewLeases)
	go e.every(renewEvery, e.takeOver)
	go e.every(pollCancel, e.pollCancels)
	go e.every(time.Hour, e.dropFiles)
	return e
}

func NewID() string { return "run_" + rand.Text() }

func (e *Engine) HasModel(name string) bool { _, ok := e.Models[name]; return ok }

func (e *Engine) Subscribe(id string) *Subscription { return e.hub.subscribe(id) }

// Working reports whether this instance runs the loop, which means that
// subscribers here get every event live.
func (e *Engine) Working(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.working[id] != nil
}

// Feed receives the live events of a run from whichever instance works on it,
// this one included. Use it while this instance does not work on the run.
func (e *Engine) Feed(id string) *relay.Feed { return e.relay.Subscribe(id) }

// Message is one that a new run begins with.
type Message struct {
	Role, Content string
	Files         []module.File
}

// From names a run whose history another one begins with, up to an event.
type From struct {
	Run   string `json:"run"`
	After int64  `json:"after"`
}

// Create stores a new run and starts it. It returns the last stored sequence number.
func (e *Engine) Create(ctx context.Context, id string, cfg Config, from *From, messages []Message) (int64, error) {
	if err := e.begin(); err != nil {
		return 0, err
	}
	defer e.active.Done()
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		return 0, err
	}
	var drafts []draft
	source := ""
	if from != nil {
		source = from.Run
		if drafts, err = e.history(ctx, cfg, *from); err != nil {
			return 0, err
		}
	}
	for _, m := range messages {
		if m.Role == userEvent {
			drafts = append(drafts, draft{userEvent, userData{m.Content, m.Files}})
		} else {
			drafts = append(drafts, draft{m.Role, llm.Message{Content: m.Content}})
		}
	}
	s := newSession(id, cfg.By.Tenant, cfg, e.Models[cfg.Model])
	events, err := s.events(append(drafts, draft{StatusEvent, StatusData{Status: Running}}))
	if err != nil {
		return 0, err
	}
	if err := e.fetch(ctx, s, events); err != nil {
		return 0, err
	}
	for _, ev := range events {
		if err := s.apply(ev); err != nil {
			return 0, err
		}
	}
	s.files = nil
	switch {
	case len(s.pending) > 0:
		return 0, server.Invalid("from.after: the calls before this event have no result yet")
	case len(s.history) == 0 || s.history[len(s.history)-1].role != userEvent:
		return 0, server.Invalid("messages must end with a user message")
	}
	// A dropped request must not leave the outcome of the write unknown.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	row := store.Run{ID: id, Tenant: cfg.By.Tenant, Subject: cfg.By.Subject, Status: string(Running), Config: rawCfg, LastSeq: s.seq, CreatedAt: time.Now()}
	if err := e.store.Create(wctx, row, e.id, events, filesOf(drafts), source, s.tell(Running, s.seq)); err != nil {
		return 0, err
	}
	seq := s.seq
	e.start(s, false)
	return seq, nil
}

type ToolResult struct {
	CallID  string `json:"call_id"`
	Content string `json:"content"`
}

type Input struct {
	Message     string        `json:"message"`
	Files       []module.File `json:"-"` // the caller has looked them up
	ToolResults []ToolResult  `json:"tool_results"`
	Approvals   []Approval    `json:"approvals"`
}

// Input adds tool results, decisions or a follow-up message and resumes the
// run when nothing else is missing. A run that works takes a message, and
// decisions on its deferred calls, before it asks the model again.
func (e *Engine) Input(ctx context.Context, tenant, id string, in Input) (Status, int64, error) {
	if err := e.begin(); err != nil {
		return "", 0, err
	}
	defer e.active.Done()
	if len(in.Files) > 0 {
		if external, err := e.IsExternal(ctx, tenant, id); err == nil && external {
			return "", 0, server.Invalid("this agent cannot read attached files")
		}
	}
	queueable := len(in.ToolResults) == 0
	seen := map[string]bool{}
	for _, a := range in.Approvals {
		if seen[a.CallID] {
			return "", 0, &StateError{fmt.Sprintf("call %q is decided twice", a.CallID)}
		}
		seen[a.CallID] = true
	}
	for {
		if queueable {
			data, err := json.Marshal(inboxData{userData{in.Message, in.Files}, in.Approvals})
			if err != nil {
				return "", 0, err
			}
			calls := make([]string, len(in.Approvals))
			for i, a := range in.Approvals {
				calls[i] = a.CallID
			}
			seq, ok, err := e.store.Queue(ctx, tenant, id, data, ids(in.Files), calls)
			if errors.Is(err, store.ErrNotOpen) {
				return Running, seq, &StateError{"run is not waiting for a decision on these calls"}
			}
			if ok || err != nil {
				return Running, seq, err
			}
		}
		s, cached, err := e.session(ctx, tenant, id)
		if err != nil {
			return "", 0, err
		}
		status, seq, err := e.input(ctx, s, in)
		// The cached copy is stale when another instance continued the run.
		// Judge the input once more against the stored state.
		_, refused := errors.AsType[*StateError](err)
		if cached && status != Running && (refused || errors.Is(err, store.ErrConflict)) {
			e.forget(s)
			continue
		}
		if cached && status == Running && refused {
			// A cached running copy can be stale too: another instance may
			// have settled the run while this one still shows it working.
			if row, rerr := e.store.Run(ctx, tenant, id); rerr == nil && Status(row.Status) != Running {
				e.forget(s)
				continue
			}
		}
		if queueable && status == Running && refused {
			continue // it began to work just now
		}
		return status, seq, err
	}
}

func (e *Engine) input(ctx context.Context, s *session, in Input) (Status, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == Running {
		return s.status, s.seq, &StateError{"run is still working"}
	}
	if s.cfg.External != nil {
		return e.inputExternal(ctx, s, in)
	}
	var drafts []draft
	answered := map[string]bool{}
	for _, r := range in.ToolResults {
		if !s.awaits(r.CallID, result) || answered[r.CallID] {
			return s.status, s.seq, &StateError{fmt.Sprintf("run is not waiting for a result of call %q", r.CallID)}
		}
		answered[r.CallID] = true
		drafts = append(drafts, toolResult(r.CallID, r.Content))
	}
	inPlace, deferred := 0, 0
	for _, a := range in.Approvals {
		switch {
		case answered[a.CallID]:
			return s.status, s.seq, &StateError{fmt.Sprintf("call %q is answered twice", a.CallID)}
		case s.awaits(a.CallID, approval):
			inPlace++
			drafts = append(drafts, draft{approvalEvent, a})
			if !a.Approved {
				drafts = append(drafts, toolResult(a.CallID, "Error: the user declined this call, so it did not run."))
			}
		case s.undecided(a.CallID):
			deferred++
			drafts = append(drafts, draft{approvalEvent, a})
		default:
			return s.status, s.seq, &StateError{fmt.Sprintf("run is not waiting for an approval of call %q", a.CallID)}
		}
		answered[a.CallID] = true
	}
	owed, held := s.owed()-len(in.ToolResults), len(s.held())-inPlace
	// Decisions alone on calls that wait in their place leave the others there.
	// Anything else is new for the model, and the calls that wait give up their place.
	resume := owed == 0 && (held == 0 || len(in.ToolResults) > 0 || deferred > 0)
	var enqueue json.RawMessage
	if in.Message != "" || len(in.Files) > 0 {
		if owed > 0 {
			return s.status, s.seq, &StateError{fmt.Sprintf("run still needs %d tool results before a new message", owed)}
		}
		msg := userData{in.Message, in.Files}
		var deferrals []draft
		toRun := false // approved calls that have no result yet
		for _, c := range s.pending {
			switch _, decided := s.allowed[c.ID]; {
			case !answered[c.ID] && !decided && !s.later[c.ID] && s.cfg.need(c) == approval:
				deferrals = append(deferrals, deferral(c)) // gives up its place to the message
			case !(answered[c.ID] && !approvedIn(in, c.ID)):
				toRun = true
			}
		}
		// The calls that give up their place do so at once, so a decision on them
		// is welcome from now on.
		drafts = append(drafts, deferrals...)
		if !toRun {
			drafts = append(drafts, draft{userEvent, msg})
		} else {
			// The message has to come after their results, so the loop takes it then.
			var err error
			if enqueue, err = json.Marshal(inboxData{userData: msg}); err != nil {
				return s.status, s.seq, err
			}
		}
		resume = true
	}
	status := s.status
	if resume {
		status = Running
		drafts = append(drafts, draft{StatusEvent, StatusData{Status: Running}})
	}
	st := step{drafts: drafts, status: status, enqueue: enqueue}
	if enqueue != nil {
		st.files = ids(in.Files)
	}
	if err := e.commit(ctx, s, st); err != nil {
		return s.status, s.seq, err
	}
	seq := s.seq
	if status == Running {
		e.start(s, false)
	}
	return status, seq, nil
}

func approvedIn(in Input, callID string) bool {
	return slices.ContainsFunc(in.Approvals, func(a Approval) bool { return a.CallID == callID && a.Approved })
}

// Cancel stops a run wherever it works and waits briefly for the effect.
func (e *Engine) Cancel(ctx context.Context, tenant, id string) (Status, int64, error) {
	if err := e.begin(); err != nil {
		return "", 0, err
	}
	defer e.active.Done()
	for deadline := time.Now().Add(3 * time.Second); ; {
		row, err := e.store.Run(ctx, tenant, id)
		if err != nil {
			return "", 0, err
		}
		status := Status(row.Status)
		if status.Settled() || time.Now().After(deadline) {
			return status, row.LastSeq, nil
		}
		if status == Waiting {
			s, _, err := e.session(ctx, tenant, id)
			if err != nil {
				return "", 0, err
			}
			s.mu.Lock()
			if s.status == Waiting {
				// A waiting external turn is stopped on its device first. The
				// call is bounded, so a device that never answers cannot hold
				// the cancel past the deadline of this path.
				if cp := e.externalCancel(s); cp != nil {
					cctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
					_ = cp(cctx)
					stop()
				}
				err = e.commit(ctx, s, s.closing(StatusData{Status: Cancelled}))
			}
			s.mu.Unlock()
			if err != nil && !errors.Is(err, store.ErrConflict) {
				return "", 0, err
			}
			continue // read the result, or try again after a conflict
		}
		e.mu.Lock()
		w := e.working[id]
		e.mu.Unlock()
		if w != nil {
			w.stop(errCancelled)
		}
		// Stored in any case, so that it also holds if the run changes hands now.
		if err := e.store.RequestCancel(ctx, id); err != nil {
			return "", 0, err
		}
		select {
		case <-ctx.Done():
			return "", 0, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// step is what commit stores at once.
type step struct {
	drafts []draft
	status Status
	used   store.Usage
	inbox  bool // also take the messages that wait, as the last ones before the status
	// enqueue puts a message into the inbox at once, with the files it names.
	enqueue json.RawMessage
	files   []string
	drain   bool // to wait, the inbox has to be empty
}

// tell is the fact that the run has a new status. The store adds the usage.
func (s *session) tell(status Status, seq int64) module.RunStatus {
	return module.RunStatus{RunID: s.id, Subject: s.cfg.By.Subject, Status: string(status), Seq: seq, Model: s.cfg.Model, Agent: s.cfg.Agent}
}

// closing returns the step that ends a run. Open calls get a result, because
// a provider rejects a history in which one is missing.
func (s *session) closing(d StatusData) step {
	var out []draft
	for _, c := range s.pending {
		out = append(out, toolResult(c.ID, "Error: the run stopped before this call returned a result. It may or may not have taken effect."))
	}
	for _, c := range s.open {
		out = append(out, notice(c, stoppedOutcome, ""))
	}
	return step{drafts: append(out, draft{StatusEvent, d}), status: d.Status, inbox: true}
}

// commit appends events, folds them into the session and publishes them.
// It requires s.mu.
func (e *Engine) commit(ctx context.Context, s *session, st step) error {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	var events []store.Event
	for {
		drafts := st.drafts
		change := store.Change{RunID: s.id, Tenant: s.tenant, Seq: s.seq, Status: string(st.status), Usage: st.used}
		if st.inbox && s.queued > 0 {
			waiting, err := e.store.Inbox(wctx, s.id)
			if err != nil {
				return err
			}
			add, err := s.taken(waiting, drafts)
			if err != nil {
				return err
			}
			for _, m := range waiting {
				change.Taken = append(change.Taken, m.ID)
			}
			at := len(drafts)
			if at > 0 && drafts[at-1].typ == StatusEvent {
				at--
			}
			drafts = slices.Insert(slices.Clone(drafts), at, add...)
		}
		var err error
		if events, err = s.events(drafts); err != nil {
			return err
		}
		change.Events, change.Files, change.Enqueue, change.Drain = events, append(filesOf(drafts), st.files...), st.enqueue, st.drain
		if s.status == Running {
			change.Owner = e.id
		}
		if st.status == Running {
			change.NextOwner = e.id
		}
		if st.status != s.status {
			tell := s.tell(st.status, s.seq+int64(len(events)))
			change.Tell = &tell
			if d, ok := st.drafts[len(st.drafts)-1].data.(StatusData); ok && d.Error != nil {
				change.Tell.Error = d.Error.Code
			}
		}
		if err := e.fetch(wctx, s, events); err != nil {
			return err
		}
		queued, err := e.store.Append(wctx, change)
		if errors.Is(err, store.ErrQueued) {
			if s.queued = 1; st.inbox {
				continue // another message arrived, take it too
			}
			return err
		}
		if err != nil {
			if s.status != Running {
				e.forget(s) // another instance moved on, or the outcome is unknown
			}
			return err
		}
		s.queued = queued
		break
	}
	for _, ev := range events {
		if err := s.apply(ev); err != nil {
			e.forget(s)
			return err
		}
	}
	s.files = nil
	if s.evict != nil {
		s.evict.Stop()
	}
	switch {
	case st.status == Waiting:
		s.evict = time.AfterFunc(cacheTTL, func() { e.expire(s) })
	case st.status.Settled():
		e.forget(s)
	}
	e.publishStored(s, events)
	return nil
}

// start hands the session to a loop goroutine. The caller holds e.active, so
// Close cannot have passed its Wait.
func (e *Engine) start(s *session, resumed bool) {
	ctx, stop := context.WithCancelCause(e.ctx)
	w := &worker{stop}
	e.mu.Lock()
	e.sessions[s.id] = s
	e.working[s.id] = w
	e.mu.Unlock()
	e.active.Add(1)
	go func() {
		defer e.active.Done()
		defer stop(nil)
		e.loop(ctx, w, s, resumed)
	}()
}

// session returns the cached run or loads it.
func (e *Engine) session(ctx context.Context, tenant, id string) (s *session, cached bool, err error) {
	e.mu.Lock()
	s = e.sessions[id]
	e.mu.Unlock()
	if s != nil {
		if s.tenant != tenant {
			return nil, false, store.ErrNotFound
		}
		return s, true, nil
	}
	if s, err = e.load(ctx, tenant, id); err != nil {
		return nil, false, err
	}
	if s.status != Waiting { // settled, or owned by another instance
		return s, false, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if other := e.sessions[id]; other != nil {
		return other, true, nil
	}
	e.sessions[id] = s
	s.evict = time.AfterFunc(cacheTTL, func() { e.expire(s) })
	return s, false, nil
}

// load rebuilds a run from its events.
func (e *Engine) load(ctx context.Context, tenant, id string) (*session, error) {
	row, err := e.store.Run(ctx, tenant, id)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(row.Config, &cfg); err != nil {
		return nil, err
	}
	if cfg.External == nil || cfg.External.Auth == module.AuthAPI {
		if !e.HasModel(cfg.Model) {
			return nil, &StateError{fmt.Sprintf("model %q is no longer configured", cfg.Model)}
		}
	}
	events, err := e.store.Events(ctx, id, 0)
	if err != nil {
		return nil, err
	}
	s := newSession(id, tenant, cfg, e.Models[cfg.Model])
	s.queued = row.Queued
	if err := e.fetch(ctx, s, events); err != nil {
		return nil, err
	}
	for _, ev := range events {
		if err := s.apply(ev); err != nil {
			return nil, err
		}
	}
	s.files = nil
	return s, nil
}

func (e *Engine) expire(s *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != Running {
		e.forget(s)
	}
}

func (e *Engine) forget(s *session) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sessions[s.id] == s {
		delete(e.sessions, s.id)
	}
}

func (e *Engine) every(d time.Duration, f func()) {
	tick := time.NewTicker(d)
	defer tick.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-tick.C:
			f()
		}
	}
}

func (e *Engine) dropFiles() {
	ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
	defer cancel()
	if err := e.store.DropUnusedFiles(ctx); err != nil {
		slog.Warn("could not remove unused files", "error", err)
	}
}

func (e *Engine) leases() map[string]*worker {
	e.mu.Lock()
	defer e.mu.Unlock()
	return maps.Clone(e.working)
}

// pollCancels picks up cancel requests that other instances received.
func (e *Engine) pollCancels() {
	held := e.leases()
	if len(held) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, writeTimeout)
	defer cancel()
	ids, err := e.store.CancelRequests(ctx, e.id)
	if err != nil {
		slog.Warn("could not read cancel requests", "error", err)
		return
	}
	for _, id := range ids {
		if w := held[id]; w != nil {
			w.stop(errCancelled)
		}
	}
}

func (e *Engine) renewLeases() {
	held := e.leases()
	if len(held) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, renewEvery)
	defer cancel()
	kept, err := e.store.Renew(ctx, e.id, slices.Collect(maps.Keys(held)))
	if err != nil {
		// Keep working: every write checks the lease again.
		slog.Warn("could not renew leases", "error", err)
		return
	}
	for _, id := range kept {
		delete(held, id)
	}
	// Either taken over, or finished since the snapshot and no longer listening.
	for _, w := range held {
		w.stop(errHandover)
	}
}

// takeOver continues runs whose instance disappeared.
func (e *Engine) takeOver() {
	for more := true; more && e.begin() == nil; e.active.Done() {
		more = e.claim()
	}
}

// claim takes one batch and reports whether there may be more.
func (e *Engine) claim() bool {
	ctx, cancel := context.WithTimeout(e.ctx, store.Lease/2) // claims expire too
	defer cancel()
	claims, err := e.store.ClaimExpired(ctx, e.id, claimLimit)
	if err != nil {
		slog.Warn("could not look for abandoned runs", "error", err)
		return false
	}
	held := e.leases()
	for _, c := range claims {
		if held[c.ID] != nil {
			continue // ours, with a renewal that came too late
		}
		s, err := e.load(ctx, c.Tenant, c.ID) // a cached copy would be out of date
		if err != nil {                       // the lease expires again and another instance may try
			slog.Error("could not resume run", "run", c.ID, "error", err)
			continue
		}
		slog.Info("resuming abandoned run", "run", c.ID, "seq", s.seq)
		// Clients on other instances may hold text of the step that was lost.
		e.publishRetry(s, 1)
		e.start(s, true)
	}
	return len(claims) == claimLimit
}

func (e *Engine) begin() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return ErrClosing
	}
	e.active.Add(1)
	return nil
}

// Close refuses new work and lets active runs finish until ctx ends. Whatever
// still runs then is released for another instance, or for this one after a restart.
func (e *Engine) Close(ctx context.Context) {
	e.mu.Lock()
	e.closing = true
	e.mu.Unlock()
	done := make(chan struct{})
	go func() { e.active.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
	e.cancel(errHandover)
	<-done
	rctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	if err := e.store.Release(rctx, e.id); err != nil {
		slog.Warn("could not release leases", "error", err) // they expire on their own
	}
	e.hub.dropAll()
}
