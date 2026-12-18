package run

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// history copies what another run of the same person knows up to an event.
func (e *Engine) history(ctx context.Context, cfg Config, from From) ([]draft, error) {
	row, err := e.store.Run(ctx, cfg.By.Tenant, from.Run)
	if err != nil {
		return nil, err
	}
	if cfg.By.Subject != "" && row.Subject != cfg.By.Subject {
		return nil, store.ErrNotFound
	}
	if from.After < 0 || from.After > row.LastSeq {
		return nil, server.Invalid(fmt.Sprintf("from.after must be between 0 and %d", row.LastSeq))
	}
	var old Config
	if err := json.Unmarshal(row.Config, &old); err != nil {
		return nil, err
	}
	events, err := e.store.Events(ctx, from.Run, 0)
	if err != nil {
		return nil, err
	}
	var out []draft
	for _, ev := range events {
		if ev.Seq > from.After {
			break
		}
		switch ev.Type {
		case assistantEvent:
			var d assistantData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return nil, err
			}
			// Only the model that wrote it can read it, and Anthropic binds thinking
			// to the system prompt, which changes with a new brief or new settings.
			if old.Model != cfg.Model || old.System != cfg.System {
				d.Replay = nil
			}
			out = append(out, draft{ev.Type, d})
		case sessionEvent: // the copy continues the program session, not its turn
			var d sessionData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return nil, err
			}
			out = append(out, draft{ev.Type, sessionData{Session: d.Session}})
		case userEvent, toolEvent, compactEvent, noticeEvent, goalCheckEvent:
			out = append(out, draft{ev.Type, ev.Data})
		case deferredEvent: // its approval stays with the other run
			var d deferredData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				return nil, err
			}
			out = append(out, toolResult(d.CallID, notHereText))
		}
	}
	return out, nil
}

// ModelOf returns the name of the model that a run uses.
func (e *Engine) ModelOf(ctx context.Context, tenant, id string) (string, error) {
	row, err := e.store.Run(ctx, tenant, id)
	if err != nil {
		return "", err
	}
	var cfg Config
	err = json.Unmarshal(row.Config, &cfg)
	return cfg.Model, err
}

func filesOf(drafts []draft) (out []string) {
	for _, d := range drafts {
		if u, ok := d.data.(userData); ok {
			out = append(out, ids(u.Files)...)
		}
	}
	return out
}

func ids(files []module.File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.ID
	}
	return out
}
