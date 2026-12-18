package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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

// runServerTools executes the open calls that belong to this server and stores
// each result as it arrives, so that a crash loses as few as possible.
func (e *Engine) runServerTools(ctx context.Context, s *session, resumed bool) error {
	var unknown []draft
	var calls []llm.ToolCall
	for _, c := range s.pending {
		t := s.cfg.serverTool(c.Name)
		switch {
		case s.later[c.ID], s.cfg.need(c) != nothing && !s.allowed[c.ID]: // waits for the caller
		case resumed && !t.Repeatable:
			unknown = append(unknown, toolResult(c.ID, "Error: the server restarted while this call was running, so its "+
				"outcome is unknown. It may have taken effect. Check before you repeat it."))
		default:
			calls = append(calls, c)
		}
	}
	if len(unknown) > 0 {
		if err := e.advance(ctx, s, step{drafts: unknown, status: Running}); err != nil {
			return err
		}
	}
	results := make(chan draft, len(calls))
	slots := make(chan struct{}, parallelTools)
	for _, c := range calls {
		go func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results <- e.runTool(ctx, s, c)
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

func (e *Engine) runTool(ctx context.Context, s *session, c llm.ToolCall) (result draft) {
	var out string
	defer func() {
		if p := recover(); p != nil {
			result = toolResult(c.ID, "Error: the tool failed with an internal error.")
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
		return draft{laterEvent, laterData{c.ID}}
	}
	if err != nil {
		return toolResult(c.ID, "Error: "+truncate(err.Error(), 2000))
	}
	return toolResult(c.ID, truncate(out, maxToolOutput))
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
