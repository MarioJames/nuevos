package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Turn plumbing: a call of kind "agent" runs a coding program on this
// computer and uploads its events to the server in batches. The turns keep
// running (and uploading) across stream reconnects; only shutting this
// client down stops them.

const (
	turnFlushInterval = 300 * time.Millisecond
	turnMaxEvents     = 64
	turnMaxBytes      = 256 << 10
	turnDecideBuffer  = 64
	turnShutdownGrace = 5 * time.Second
)

func turnStartedMessage(program, dir string) string {
	if isZh() {
		return fmt.Sprintf("开始在 %s 运行程序 %s。", dir, program)
	}
	return fmt.Sprintf("Starting %s in %s.", program, dir)
}

func turnFinishedMessage(program, dir, outcome string) string {
	if isZh() {
		return fmt.Sprintf("程序 %s 在 %s 的运行已结束：%s。", program, dir, outcome)
	}
	return fmt.Sprintf("Finished %s in %s: %s.", program, dir, outcome)
}

// resolveTurnDir turns turn.Dir into a checked directory, like a run call's
// working directory through resolveCwd.
func resolveTurnDir(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("dir is required")
	}
	resolved, err := resolveCwd(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("working directory does not exist: %s", resolved)
	}
	return resolved, nil
}

type runningTurn struct {
	id        string
	turn      agentTurn
	ctx       context.Context
	cancel    context.CancelFunc
	decideCh  chan agentDecision
	notify    chan struct{}
	uploadOut chan struct{}
	startedAt time.Time

	mu         sync.Mutex
	seq        int64
	queue      []agentEvent
	final      bool
	finalEvent agentEvent
}

// emit numbers the event, queues it for upload, and wakes the uploader.
// The first done or error event ends the turn; anything after it is dropped.
func (rt *runningTurn) emit(ev agentEvent) {
	rt.mu.Lock()
	if rt.final {
		rt.mu.Unlock()
		return
	}
	rt.seq++
	ev.Seq = rt.seq
	rt.queue = append(rt.queue, ev)
	if ev.Type == "done" || ev.Type == "error" {
		rt.final = true
		rt.finalEvent = ev
	}
	rt.mu.Unlock()
	select {
	case rt.notify <- struct{}{}:
	default:
	}
}

func (rt *runningTurn) hasFinal() (agentEvent, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.finalEvent, rt.final
}

func (rt *runningTurn) dropThrough(seq int64) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	n := 0
	for n < len(rt.queue) && rt.queue[n].Seq <= seq {
		n++
	}
	rt.queue = append([]agentEvent(nil), rt.queue[n:]...)
}

type agentTurns struct {
	httpClient    *http.Client
	server        string
	token         string
	postCtx       context.Context
	log           func(format string, args ...any)
	flushInterval time.Duration
	baseBackoff   time.Duration
	maxBackoff    time.Duration

	mu      sync.Mutex
	running map[string]*runningTurn
	seen    *seenCalls
	wg      sync.WaitGroup
}

func newAgentTurns(c *client, postCtx context.Context) *agentTurns {
	t := &agentTurns{
		httpClient:    c.httpClient,
		server:        strings.TrimRight(c.cfg.Server, "/"),
		token:         c.cfg.Token,
		postCtx:       postCtx,
		flushInterval: turnFlushInterval,
		baseBackoff:   c.baseBackoff,
		maxBackoff:    c.maxBackoff,
		running:       map[string]*runningTurn{},
		seen:          newSeenCalls(),
	}
	t.log = func(format string, args ...any) { c.logLine(format, args...) }
	return t
}

func (t *agentTurns) logf(format string, args ...any) {
	if t.log != nil {
		t.log(format, args...)
	}
}

// start begins a turn unless this call id was already started here. It
// returns at once; the program runs in its own goroutine.
func (t *agentTurns) start(ctx context.Context, id string, input json.RawMessage) {
	if id == "" || !t.seen.mark(id) {
		return
	}
	var turn agentTurn
	if err := decodeInput(input, &turn); err != nil {
		// An undecodable turn still gets its one error event below: with an
		// empty program name it reports as not installed.
		turn = agentTurn{}
	}
	turnCtx, cancel := context.WithCancel(ctx)
	rt := &runningTurn{
		id:        id,
		turn:      turn,
		ctx:       turnCtx,
		cancel:    cancel,
		decideCh:  make(chan agentDecision, turnDecideBuffer),
		notify:    make(chan struct{}, 1),
		uploadOut: make(chan struct{}),
		startedAt: time.Now(),
	}
	t.mu.Lock()
	if _, ok := t.running[id]; ok {
		t.mu.Unlock()
		cancel()
		return
	}
	t.running[id] = rt
	t.mu.Unlock()

	go t.uploadLoop(rt)
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer cancel()
		defer func() {
			t.mu.Lock()
			delete(t.running, id)
			t.mu.Unlock()
		}()
		t.runTurn(rt)
	}()
}

func (t *agentTurns) runTurn(rt *runningTurn) {
	term := func() {
		if ev, ok := rt.hasFinal(); ok {
			t.logf("%s", turnFinishedMessage(rt.turn.Program, rt.turn.Dir, turnOutcome(ev)))
		}
	}
	prog, ok := agentPrograms[rt.turn.Program]
	if !ok {
		rt.emit(agentEvent{Type: "error", Code: "not_installed",
			Message: fmt.Sprintf("The program %q is not available on this computer.", rt.turn.Program)})
		<-rt.uploadOut
		term()
		return
	}
	dir, err := resolveTurnDir(rt.turn.Dir)
	if err != nil {
		rt.emit(agentEvent{Type: "error", Code: "bad_dir", Message: err.Error()})
		<-rt.uploadOut
		term()
		return
	}
	t.logf("%s", turnStartedMessage(rt.turn.Program, dir))
	prog.run(rt.ctx, rt.turn, dir, rt.emit, rt.decideCh)
	// The program owes exactly one final event; fill it in if it did not.
	if _, ok := rt.hasFinal(); !ok {
		if rt.ctx.Err() != nil {
			rt.emit(agentEvent{Type: "error", Code: "cancelled", Message: "The turn was cancelled."})
		} else {
			rt.emit(agentEvent{Type: "error", Code: "failed", Message: "The program ended without a result."})
		}
	}
	<-rt.uploadOut
	term()
}

func turnOutcome(ev agentEvent) string {
	if ev.Type == "done" {
		return "done"
	}
	if ev.Code != "" {
		return "error: " + ev.Code
	}
	return "error"
}

// decide hands a person's answer to the running turn. It never blocks: a
// full channel drops the decision, and repeats are the program's concern.
func (t *agentTurns) decide(id string, d agentDecision) {
	t.mu.Lock()
	rt := t.running[id]
	t.mu.Unlock()
	if rt == nil {
		return
	}
	select {
	case rt.decideCh <- d:
	default:
	}
}

// cancel stops the turn's program through its context.
func (t *agentTurns) cancel(id string) {
	t.mu.Lock()
	rt := t.running[id]
	t.mu.Unlock()
	if rt != nil {
		rt.cancel()
	}
}

func (t *agentTurns) wait() {
	t.wg.Wait()
}

// finished returns a channel closed when every started turn is over. It is
// for the shutdown path of serve.
func (t *agentTurns) finished() chan struct{} {
	ch := make(chan struct{})
	go func() {
		t.wg.Wait()
		close(ch)
	}()
	return ch
}

type eventsBody struct {
	Events []agentEvent `json:"events"`
}

// uploadLoop sends queued events in batches until the final event is
// accepted (or the post context ends, at shutdown). Events are only dropped
// once the server has them.
func (t *agentTurns) uploadLoop(rt *runningTurn) {
	defer close(rt.uploadOut)
	var lastSend time.Time
	for {
		rt.mu.Lock()
		if len(rt.queue) == 0 {
			done := rt.final
			rt.mu.Unlock()
			if done {
				return
			}
			select {
			case <-rt.notify:
				continue
			case <-t.postCtx.Done():
				return
			}
		}
		batch, _ := pickBatch(rt.queue)
		finalInBatch := rt.final && len(batch) == len(rt.queue)
		full := len(batch) >= turnMaxEvents || len(batch) < len(rt.queue)
		var wait time.Duration
		if !full {
			var earliest time.Time
			if !lastSend.IsZero() {
				earliest = lastSend.Add(t.flushInterval)
			} else if !finalInBatch {
				earliest = rt.startedAt.Add(t.flushInterval)
			}
			if earliest.After(time.Now()) {
				wait = time.Until(earliest)
			}
		}
		rt.mu.Unlock()
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-rt.notify:
				timer.Stop()
			case <-t.postCtx.Done():
				timer.Stop()
				return
			}
			continue
		}
		last := batch[len(batch)-1].Seq
		outcome, gapLast := t.postBatch(rt.id, batch)
		lastSend = time.Now()
		switch outcome {
		case postAccepted:
			rt.dropThrough(last)
		case postGap:
			rt.dropThrough(gapLast)
		case postDropped:
			rt.dropThrough(last)
		case postAborted:
			return
		}
	}
}

// pickBatch takes the front of the queue up to the per-request limits. The
// first event is always taken, even when it alone is over the byte limit.
func pickBatch(queue []agentEvent) ([]agentEvent, int) {
	var batch []agentEvent
	size := 0
	for _, ev := range queue {
		if len(batch) >= turnMaxEvents {
			break
		}
		b, err := json.Marshal(ev)
		n := len(b)
		if err != nil {
			n = 1 << 20
		}
		if len(batch) > 0 && size+n+1 > turnMaxBytes {
			break
		}
		batch = append(batch, ev)
		size += n + 1
	}
	return batch, size
}

type postOutcome int

const (
	postAccepted postOutcome = iota
	postGap
	postDropped
	postAborted
)

// postBatch sends one batch. Network errors, 429 and 5xx are retried with
// backoff keeping the same batch; a 409 reports the server's last sequence
// so the caller resends from there; other answers drop the batch.
func (t *agentTurns) postBatch(id string, batch []agentEvent) (postOutcome, int64) {
	body, err := json.Marshal(eventsBody{Events: batch})
	if err != nil {
		return postDropped, 0
	}
	backoff := t.baseBackoff
	for {
		status, gapLast, netErr := t.postOnce(id, body)
		if netErr == nil {
			switch {
			case status == http.StatusNoContent:
				return postAccepted, 0
			case status == http.StatusConflict:
				return postGap, gapLast
			case status == http.StatusTooManyRequests || status >= 500:
				// Retry below.
			case status >= 400:
				t.logf("dropping %d turn events for %s: server answered %d", len(batch), id, status)
				return postDropped, 0
			default:
				return postAccepted, 0
			}
		}
		wait := jitteredBackoff(backoff, t.maxBackoff)
		select {
		case <-t.postCtx.Done():
			return postAborted, 0
		case <-time.After(wait):
		}
		backoff = nextBackoff(backoff, t.maxBackoff)
	}
}

func (t *agentTurns) postOnce(id string, body []byte) (int, int64, error) {
	reqCtx, cancel := context.WithTimeout(t.postCtx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost,
		t.server+"/v1/devices/link/calls/"+url.PathEscape(id)+"/events", bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Authorization", "Device "+t.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.httpClient.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status == http.StatusConflict {
		var gap struct {
			Error struct {
				Code string `json:"code"`
				Last int64  `json:"last"`
			} `json:"error"`
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = json.Unmarshal(raw, &gap)
		return status, gap.Error.Last, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return status, 0, nil
}
