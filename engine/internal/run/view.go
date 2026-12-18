package run

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/store"
)

type View struct {
	ID               string         `json:"id"`
	Status           Status         `json:"status"`
	Model            string         `json:"model"`
	Approve          string         `json:"approve,omitempty"`
	Output           string         `json:"output,omitempty"`
	PendingToolCalls []llm.ToolCall `json:"pending_tool_calls,omitempty"` // the caller runs them
	PendingApprovals []llm.ToolCall `json:"pending_approvals,omitempty"`  // the caller decides on them
	Error            *Error         `json:"error,omitempty"`
	Usage            store.Usage    `json:"usage"`
	CreatedAt        time.Time      `json:"created_at"`
}

// View reads the stored state, so any instance can answer.
func (e *Engine) View(ctx context.Context, tenant, id string) (View, error) {
	row, err := e.store.Run(ctx, tenant, id)
	if err != nil {
		return View{}, err
	}
	var cfg Config
	if err := json.Unmarshal(row.Config, &cfg); err != nil {
		return View{}, err
	}
	v := View{ID: id, Status: Status(row.Status), Model: cfg.Model, Approve: cfg.Approve, Usage: row.Usage, CreatedAt: row.CreatedAt}
	switch v.Status {
	case Failed:
		var d StatusData
		if _, err := e.last(ctx, id, StatusEvent, &d); err != nil {
			return v, err
		}
		v.Error = d.Error
	case Completed, Waiting:
		var m llm.Message
		seq, err := e.last(ctx, id, assistantEvent, &m)
		if err != nil {
			return v, err
		}
		v.Output = m.Content
		if v.Status == Waiting && cfg.External == nil {
			if err := e.addPending(ctx, &v, &cfg, seq, m.ToolCalls); err != nil {
				return v, err
			}
		}
	}
	if cfg.External != nil {
		if v.Status == Running || v.Status == Waiting {
			return v, e.addExternalPending(ctx, &v)
		}
		return v, nil
	}
	if v.Status == Running || v.Status == Waiting {
		return v, e.addDeferred(ctx, &v)
	}
	return v, nil
}

// addExternalPending lists the calls of an external run whose program waits
// for the person's decision and has not got a result yet.
func (e *Engine) addExternalPending(ctx context.Context, v *View) error {
	events, err := e.store.EventsOf(ctx, v.ID, assistantEvent, toolEvent, permissionEvent, approvalEvent)
	if err != nil {
		return err
	}
	calls := map[string]llm.ToolCall{}
	var waiting []string
	unwait := func(id string) {
		waiting = slices.DeleteFunc(waiting, func(w string) bool { return w == id })
	}
	for _, ev := range events {
		switch ev.Type {
		case assistantEvent:
			var d assistantData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return err
			}
			for _, c := range d.ToolCalls {
				calls[c.ID] = c
			}
		case toolEvent:
			var d struct {
				ToolCallID string `json:"tool_call_id"`
			}
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return err
			}
			unwait(d.ToolCallID)
		case permissionEvent:
			var d permissionData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return err
			}
			if _, ok := calls[d.CallID]; !ok {
				calls[d.CallID] = llm.ToolCall{ID: d.CallID, Name: d.Name, Arguments: d.Arguments}
			}
			if !slices.Contains(waiting, d.CallID) {
				waiting = append(waiting, d.CallID)
			}
		case approvalEvent:
			var d Approval
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return err
			}
			unwait(d.CallID)
		}
	}
	for _, id := range waiting {
		v.PendingApprovals = append(v.PendingApprovals, calls[id])
	}
	return nil
}

// addDeferred adds the deferred calls that wait for a decision.
func (e *Engine) addDeferred(ctx context.Context, v *View) error {
	events, err := e.store.EventsOf(ctx, v.ID, deferredEvent, approvalEvent, noticeEvent)
	if err != nil {
		return err
	}
	var open []llm.ToolCall
	for _, ev := range events {
		var d deferredData // the call ID is all that the others have in common with it
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			return err
		}
		open = slices.DeleteFunc(open, func(c llm.ToolCall) bool { return c.ID == d.CallID })
		if ev.Type == deferredEvent {
			open = append(open, llm.ToolCall{ID: d.CallID, Name: d.Name, Arguments: d.Arguments})
		}
	}
	v.PendingApprovals = append(v.PendingApprovals, open...)
	return nil
}

func (e *Engine) last(ctx context.Context, id, typ string, v any) (int64, error) {
	ev, err := e.store.LastEvent(ctx, id, typ)
	if err != nil || ev == nil {
		return 0, err
	}
	return ev.Seq, json.Unmarshal(ev.Data, v)
}

// addPending sorts the calls of the last answer that still need the caller.
func (e *Engine) addPending(ctx context.Context, v *View, cfg *Config, after int64, calls []llm.ToolCall) error {
	events, err := e.store.Events(ctx, v.ID, after)
	if err != nil {
		return err
	}
	answered, decided, later := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, ev := range events {
		var d struct {
			ToolCallID string `json:"tool_call_id"`
			CallID     string `json:"call_id"`
		}
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			return err
		}
		switch ev.Type {
		case toolEvent:
			answered[d.ToolCallID] = true
		case approvalEvent:
			decided[d.CallID] = true
		case laterEvent:
			later[d.CallID] = true
		}
	}
	for _, c := range calls {
		switch {
		case answered[c.ID]:
		case later[c.ID]:
			// A module answers its own calls. Only a question is for the caller.
			if cfg.serverTool(c.Name).Set == Own {
				v.PendingToolCalls = append(v.PendingToolCalls, c)
			}
		case decided[c.ID]:
		case cfg.need(c) == approval:
			v.PendingApprovals = append(v.PendingApprovals, c)
		case cfg.need(c) == result:
			v.PendingToolCalls = append(v.PendingToolCalls, c)
		}
	}
	return nil
}
