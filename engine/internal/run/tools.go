package run

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

const (
	parallelTools = 8
	// maxToolOutput keeps one oversized result from filling the context window.
	maxToolOutput = 100_000
)

// ServerTools resolves the tools that a new run executes here, and what their
// toolsets want the model to know. Tools that the person may not use are left
// out, so the model does not try them.
func (e *Engine) ServerTools(ctx context.Context, who *server.Rights, grants map[string]json.RawMessage) (out []ServerTool, brief string, err error) {
	for _, set := range slices.Sorted(maps.Keys(grants)) {
		scope := module.Scope{Tenant: who.Tenant, Subject: who.Subject, Grant: grants[set], Grants: grants}
		tools, err := e.Toolsets[set].Tools(ctx, scope)
		if err != nil {
			return nil, "", err
		}
		for _, t := range tools {
			if t.Needs == "" {
				return nil, "", fmt.Errorf("tool %s__%s does not say which permission it needs", set, t.Name)
			}
			if _, ok := who.Allow(set+":"+t.Needs, t.Owned); !ok {
				continue
			}
			out = append(out, ServerTool{Tool: llm.Tool{Name: set + "__" + t.Name, Description: t.Description, Parameters: t.Parameters}, Set: set, Needs: set + ":" + t.Needs, Owned: t.Owned, Repeatable: t.Repeatable, Changes: t.Changes})
		}
		if b, ok := e.Toolsets[set].(module.Briefer); ok {
			if _, ok := who.Allow(set+":read", true); ok {
				text, err := b.Brief(ctx, scope)
				if err != nil {
					return nil, "", err
				}
				brief = strings.TrimSpace(brief + "\n\n" + text)
			}
		}
	}
	return out, brief, nil
}

// CallServerTool runs one server tool that cfg granted to a run, on behalf of by.
// It re-checks the caller's live permissions and never stores a result in the run.
func (e *Engine) CallServerTool(ctx context.Context, by server.Identity, runID string, cfg Config, toolName, arguments string) (string, error) {
	t := cfg.serverTool(toolName)
	if t == nil {
		return "", server.Fail(http.StatusForbidden, "forbidden", fmt.Sprintf("tool %q is not granted to this run", toolName))
	}
	if e.Toolsets[t.Set] == nil {
		return "", server.Fail(http.StatusServiceUnavailable, "unavailable", fmt.Sprintf("toolset %q is not available", t.Set))
	}
	who, err := e.Rights(ctx, by)
	if err != nil {
		return "", err
	}
	owner, ok := who.Allow(t.Needs, t.Owned)
	if !ok {
		return "", server.Fail(http.StatusForbidden, "forbidden", "missing permission "+t.Needs)
	}
	if t.Changes {
		slog.Info("tool", "tenant", by.Tenant, "subject", by.Subject, "run", runID, "name", toolName, "source", "block_action")
	}
	if arguments == "" {
		arguments = "{}"
	}
	out, err := e.Toolsets[t.Set].Call(ctx, module.Scope{Tenant: by.Tenant, Subject: by.Subject, Owner: owner, RunID: runID, CallID: "act_" + rand.Text(), Grant: cfg.Grants[t.Set], Grants: cfg.Grants}, strings.TrimPrefix(toolName, t.Set+"__"), arguments)
	if errors.Is(err, module.ErrLater) {
		return "", server.Fail(http.StatusBadRequest, "invalid_request", "async tools cannot run inside a block action")
	}
	return truncate(out, maxToolOutput), err
}

// runServerTools executes the calls that belong to this server and stores each
// result as it arrives, so that a crash loses as few as possible. Decisions on
// deferred calls are carried out once every call of the last answer has its
// result, because a notice must not come between a call and its result.
func (e *Engine) runServerTools(ctx context.Context, s *session, resumed bool) error {
	if err := e.runPending(ctx, s, resumed); err != nil {
		return err
	}
	if len(s.pending) > 0 || len(s.choices) == 0 {
		return nil
	}
	var drafts []draft
	var calls []llm.ToolCall
	for _, c := range s.open {
		approved, ok := s.choices[c.ID]
		switch {
		case !ok:
		case !approved:
			drafts = append(drafts, notice(c, declinedOutcome, ""))
		case resumed && !s.cfg.serverTool(c.Name).Repeatable:
			drafts = append(drafts, notice(c, approvedOutcome, unknownOutcome))
		default:
			calls = append(calls, c)
		}
	}
	if len(drafts) > 0 {
		if err := e.advance(ctx, s, step{drafts: drafts, status: Running}); err != nil {
			return err
		}
	}
	return e.runCalls(ctx, s, calls, true)
}

const unknownOutcome = "Error: the server restarted while this call was running, so its " +
	"outcome is unknown. It may have taken effect. Check before you repeat it."

func (e *Engine) runPending(ctx context.Context, s *session, resumed bool) error {
	var unknown []draft
	var calls []llm.ToolCall
	for _, c := range s.pending {
		t := s.cfg.serverTool(c.Name)
		switch {
		case s.later[c.ID], s.cfg.need(c) != nothing && !s.allowed[c.ID]: // waits for the caller
		case resumed && !t.Repeatable:
			unknown = append(unknown, toolResult(c.ID, unknownOutcome))
		default:
			calls = append(calls, c)
		}
	}
	if len(unknown) > 0 {
		if err := e.advance(ctx, s, step{drafts: unknown, status: Running}); err != nil {
			return err
		}
	}
	return e.runCalls(ctx, s, calls, false)
}

// runCalls executes calls in parallel and stores each result. The results of
// deferred calls become notices.
func (e *Engine) runCalls(ctx context.Context, s *session, calls []llm.ToolCall, deferred bool) error {
	results := make(chan draft, len(calls))
	slots := make(chan struct{}, parallelTools)
	for _, c := range calls {
		go func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results <- e.runTool(ctx, s, c, deferred)
		}()
	}
	for left := len(calls); left > 0; {
		batch := []draft{<-results}
		for more := true; more; {
			select {
			case r := <-results:
				batch = append(batch, r)
			default:
				more = false
			}
		}
		if ctx.Err() != nil { // the results only say that they were interrupted
			return ctx.Err()
		}
		left -= len(batch)
		if err := e.advance(ctx, s, step{drafts: batch, status: Running}); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (e *Engine) runTool(ctx context.Context, s *session, c llm.ToolCall, deferred bool) (result draft) {
	as := func(c llm.ToolCall, out string) draft { return toolResult(c.ID, out) }
	if deferred {
		as = func(c llm.ToolCall, out string) draft { return notice(c, approvedOutcome, out) }
	}
	var out string
	defer func() {
		if p := recover(); p != nil {
			result = as(c, "Error: the tool failed with an internal error.")
		}
	}()
	if ctx.Err() != nil {
		return draft{}
	}
	var err error
	t := s.cfg.serverTool(c.Name)
	switch {
	case t == nil:
		err = fmt.Errorf("there is no tool named %q", c.Name)
	case e.Toolsets[t.Set] == nil:
		err = fmt.Errorf("%q is not available on this server", t.Set)
	default:
		who, failed := e.Rights(ctx, s.cfg.By)
		if failed != nil {
			err = errors.New("the permission could not be checked")
			if errors.As(failed, new(*server.Error)) {
				err = failed
			}
			break
		}
		owner, ok := who.Allow(t.Needs, t.Owned)
		if !ok {
			err = errors.New("the person you work for no longer has the permission " + t.Needs)
		} else {
			set := t.Set
			if t.Changes {
				slog.Info("tool", "tenant", s.tenant, "subject", s.cfg.By.Subject, "run", s.id, "name", c.Name)
			}
			out, err = e.Toolsets[set].Call(ctx, module.Scope{Tenant: s.tenant, Subject: s.cfg.By.Subject, Owner: owner, RunID: s.id, CallID: c.ID, Grant: s.cfg.Grants[set], Grants: s.cfg.Grants}, strings.TrimPrefix(c.Name, set+"__"), c.Arguments)
		}
	}
	if errors.Is(err, module.ErrLater) {
		if deferred { // its place in the history is gone
			return as(c, "Error: this tool answers later, which it cannot do for a call that waited for approval.")
		}
		return draft{laterEvent, laterData{c.ID}}
	}
	if err != nil {
		return as(c, "Error: "+truncate(err.Error(), 2000))
	}
	return as(c, truncate(out, maxToolOutput))
}

// truncate keeps the head and the tail, where results usually say what matters.
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	head, tail := limit*3/4, len(s)-limit/4
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	for tail < len(s) && !utf8.RuneStart(s[tail]) {
		tail++
	}
	return fmt.Sprintf("%s\n\n[%d bytes omitted]\n\n%s", s[:head], tail-head, s[tail:])
}
