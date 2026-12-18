package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/llm"
	"github.com/MarioJames/nuevos/engine/internal/llm/anthropic"
	"github.com/MarioJames/nuevos/engine/internal/llm/responses"
	"github.com/MarioJames/nuevos/engine/internal/store"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// ProtocolName is the short name of a model's protocol, as an external
// program and the relay use it. It is "" for a protocol not configured here.
func ProtocolName(p llm.Protocol) string {
	switch p.(type) {
	case anthropic.Messages:
		return "anthropic"
	case responses.Responses:
		return "responses"
	case llm.Chat:
		return "chat"
	default:
		return ""
	}
}

// ExternalOffer finds the module that runs programs on devices, when the
// devices module is on.
func (e *Engine) ExternalOffer() (module.External, bool) { return e.externalOffer() }

// externalOffer finds the module that runs programs on devices, when the
// devices module is on.
func (e *Engine) externalOffer() (module.External, bool) {
	if e.Offers == nil {
		return nil, false
	}
	return module.Find[module.External](e.Offers)
}

func (e *Engine) relayForExternal(ctx context.Context, runID string, cfg Config) (*module.ExternalRelay, error) {
	if e.relayForFn != nil {
		return e.relayForFn(ctx, runID, cfg)
	}
	return e.relayFor(ctx, runID, cfg)
}

func (e *Engine) relayUsageExternal(ctx context.Context, runID string) (store.Usage, error) {
	if e.relayUsageFn != nil {
		return e.relayUsageFn(ctx, runID)
	}
	return e.relayUsage(ctx, runID)
}

// IsExternal reports whether the run was started for an external agent.
func (e *Engine) IsExternal(ctx context.Context, tenant, id string) (bool, error) {
	row, err := e.store.Run(ctx, tenant, id)
	if err != nil {
		return false, err
	}
	var cfg Config
	if err := json.Unmarshal(row.Config, &cfg); err != nil {
		return false, err
	}
	return cfg.External != nil, nil
}

// externalCancel stops the turn that is open in s on its device, or returns
// nil when there is none. It reads s, so the caller must not race its writer.
func (e *Engine) externalCancel(s *session) func(context.Context) error {
	if s.cfg.External == nil || !s.extActive || s.extTurn == "" {
		return nil
	}
	ext, ok := e.externalOffer()
	if !ok {
		return nil
	}
	turn, by := s.extTurn, s.cfg.By
	return func(ctx context.Context) error { return ext.Cancel(ctx, by, turn) }
}

type extOutcome int

const (
	extSettled extOutcome = iota
	extWaiting
	extContinue
)

// workExternal drives a run whose messages go to a program on a device. It
// returns when the run waits for a decision or has settled.
func (e *Engine) workExternal(ctx context.Context, s *session, resumed bool) (err error) {
	defer func() {
		// A person cancelled this run: stop its program too. A handover is
		// not a cancel, so the next instance goes on with the same turn.
		if errors.Is(context.Cause(ctx), errCancelled) {
			if cp := e.externalCancel(s); cp != nil {
				cctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
				if cerr := cp(cctx); cerr != nil {
					slog.Warn("could not cancel the external turn", "run", s.id, "error", cerr)
				}
				stop()
			}
		}
	}()
	ext, ok := e.externalOffer()
	if !ok {
		return &failure{Error{"external_unavailable", "external agents are not available on this server"}}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(s.extPending) > 0 {
			if s.status != Waiting {
				if err := e.advance(ctx, s, step{drafts: []draft{{StatusEvent, StatusData{Status: Waiting}}}, status: Waiting}); err != nil {
					return err
				}
			}
			return nil
		}
		if !s.extActive {
			if s.extUserSeq == 0 {
				if s.queued > 0 {
					if err := e.advance(ctx, s, step{status: Running, inbox: true}); err != nil {
						return err
					}
					continue
				}
				return &failure{Error{"external_failed", "the external run has no message to send"}}
			}
			if err := e.beginExternalTurn(ctx, s, ext); err != nil {
				return err
			}
			continue
		}
		outcome, err := e.externalTurn(ctx, s, ext)
		if err != nil {
			return err
		}
		if outcome != extContinue {
			return nil
		}
	}
}

// beginExternalTurn starts the turn for the user message that waits, and
// stores a marker for it after the device accepted it, so that another
// instance goes on with this turn instead of beginning it again.
func (e *Engine) beginExternalTurn(ctx context.Context, s *session, ext module.External) error {
	cfg := *s.cfg.External
	if s.extUserFile {
		return &failure{Error{"external_files", "this agent cannot read attached files"}}
	}
	turn := module.ExternalTurn{
		Program: cfg.Program,
		Device:  cfg.Device,
		Dir:     cfg.Dir,
		Session: s.extSession,
		Message: s.extUserText,
		Ask:     s.cfg.Approve == "changes",
		Auth:    cfg.Auth,
	}
	if cfg.Auth == module.AuthAPI {
		relay, err := e.relayForExternal(ctx, s.id, s.cfg)
		if err != nil {
			return &failure{Error{"external_failed", "could not prepare the way to the model: " + err.Error()}}
		}
		if relay == nil {
			return &failure{Error{"external_failed", "could not prepare the way to the model"}}
		}
		turn.Relay = relay
	}
	id := fmt.Sprintf("%s:%d", s.id, s.extUserSeq)
	if err := ext.Begin(ctx, s.cfg.By, id, turn); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &failure{Error{"external_failed", err.Error()}}
	}
	marker := externalData{Turn: id, UserSeq: s.extUserSeq, Session: s.extSession}
	return e.advance(ctx, s, step{drafts: []draft{{externalEvent, marker}}, status: Running})
}

// externalTurn reads the events of the open turn until it waits for a
// decision, settles, or hands over to the next user message.
func (e *Engine) externalTurn(ctx context.Context, s *session, ext module.External) (extOutcome, error) {
	turnID := s.extTurn
	after := s.extSeq
	start := time.Now()
	collected := ""
	errs := 0
	for {
		if err := ctx.Err(); err != nil {
			return extSettled, err
		}
		events, err := ext.Events(ctx, s.cfg.By, turnID, after, 25*time.Second)
		if err != nil {
			if ctx.Err() != nil {
				return extSettled, ctx.Err()
			}
			errs++
			if errs > 5 {
				return extSettled, &failure{Error{"external_failed", err.Error()}}
			}
			select {
			case <-ctx.Done():
				return extSettled, ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
			continue
		}
		errs = 0
		for _, ev := range events {
			if ev.Seq <= after {
				continue
			}
			after = ev.Seq
			switch ev.Type {
			case module.ExternalText:
				if ev.Text != "" {
					collected += ev.Text
					e.publishDelta(s, ev.Text)
				}
			case module.ExternalTool:
				if s.extSeen[ev.ID] {
					// The permission for this call stored it already. Text
					// collected since then belongs to the next stored answer.
					continue
				}
				d := assistantData{
					Message:      llm.Message{Content: collected, ToolCalls: []llm.ToolCall{{ID: ev.ID, Name: ev.Name, Arguments: ev.Input}}},
					FinishReason: "tool_calls",
					DurationMS:   time.Since(start).Milliseconds(),
					ExternalTurn: turnID, ExternalSeq: ev.Seq,
				}
				collected = ""
				if err := e.advance(ctx, s, step{drafts: []draft{{assistantEvent, d}}, status: Running}); err != nil {
					return extSettled, err
				}
			case module.ExternalResult:
				content := ev.Output
				if ev.Failed {
					switch {
					case strings.HasPrefix(content, "Error: "):
					case content == "":
						content = "Error: the tool failed."
					default:
						content = "Error: " + content
					}
				}
				d := assistantData{
					Message:      llm.Message{Content: content, ToolCallID: ev.ID},
					ExternalTurn: turnID, ExternalSeq: ev.Seq,
				}
				if err := e.advance(ctx, s, step{drafts: []draft{{toolEvent, d}}, status: Running}); err != nil {
					return extSettled, err
				}
			case module.ExternalPermission:
				var drafts []draft
				if !s.extSeen[ev.ID] {
					drafts = append(drafts, draft{assistantEvent, assistantData{
						Message:      llm.Message{Content: collected, ToolCalls: []llm.ToolCall{{ID: ev.ID, Name: ev.Name, Arguments: ev.Input}}},
						FinishReason: "tool_calls",
						DurationMS:   time.Since(start).Milliseconds(),
						ExternalTurn: turnID, ExternalSeq: ev.Seq,
					}})
					collected = ""
				}
				drafts = append(drafts,
					draft{permissionEvent, permissionData{CallID: ev.ID, Request: ev.Request, Name: ev.Name, Arguments: ev.Input, ExternalTurn: turnID, ExternalSeq: ev.Seq}},
					draft{StatusEvent, StatusData{Status: Waiting}})
				if err := e.advance(ctx, s, step{drafts: drafts, status: Waiting}); err != nil {
					return extSettled, err
				}
				return extWaiting, nil
			case module.ExternalSession:
				d := sessionData{Session: ev.Session, ExternalTurn: turnID, ExternalSeq: ev.Seq}
				if err := e.advance(ctx, s, step{drafts: []draft{{sessionEvent, d}}, status: Running}); err != nil {
					return extSettled, err
				}
			case module.ExternalDone:
				text := collected
				if text == "" {
					text = ev.Text
				}
				used := store.Usage{InputTokens: ev.InputTokens, CachedTokens: ev.CachedTokens, OutputTokens: ev.OutputTokens}
				if s.cfg.External.Auth == module.AuthAPI {
					total, rerr := e.relayUsageExternal(ctx, s.id)
					if rerr != nil {
						slog.Warn("could not read the relay usage of an external run", "run", s.id, "error", rerr)
						total = s.extRelay
					}
					used = store.Usage{
						InputTokens:  max(total.InputTokens-s.extRelay.InputTokens, 0),
						CachedTokens: max(total.CachedTokens-s.extRelay.CachedTokens, 0),
						OutputTokens: max(total.OutputTokens-s.extRelay.OutputTokens, 0),
					}
				}
				d := assistantData{
					Message:      llm.Message{Content: text},
					FinishReason: "stop",
					Usage:        used,
					DurationMS:   time.Since(start).Milliseconds(),
					ExternalTurn: turnID, ExternalSeq: ev.Seq,
				}
				settled := step{drafts: []draft{{assistantEvent, d}, {StatusEvent, StatusData{Status: Completed}}}, status: Completed, used: used, drain: true}
				if err := e.advance(ctx, s, settled); err != nil {
					if !errors.Is(err, store.ErrQueued) {
						return extSettled, err
					}
					// A message waits: take it and go on with the next turn.
					next := step{drafts: []draft{{assistantEvent, d}}, status: Running, used: used, inbox: true}
					if err := e.advance(ctx, s, next); err != nil {
						return extSettled, err
					}
					return extContinue, nil
				}
				return extSettled, nil
			case module.ExternalError:
				return e.externalError(ctx, s, ev)
			default:
				slog.Warn("unknown external event", "run", s.id, "type", ev.Type)
			}
		}
	}
}

// externalError stores the end of a turn that failed or was cancelled.
func (e *Engine) externalError(ctx context.Context, s *session, ev module.ExternalEvent) (extOutcome, error) {
	if ev.Code == module.ExternalCancelled {
		st := s.closing(StatusData{Status: Cancelled})
		st.inbox = false
		if err := e.advance(ctx, s, st); err != nil {
			return extSettled, err
		}
		return extSettled, nil
	}
	code := ev.Code
	if code == "" {
		code = module.ExternalFailed
	}
	msg := ev.Message
	if msg == "" {
		switch code {
		case module.ExternalOffline:
			msg = "the device is offline; start nuevos-device run on it to run the program there"
		case module.ExternalNotInstalled:
			msg = "the program is not installed on the device"
		case module.ExternalNotLoggedIn:
			msg = "the program is not signed in on the device"
		case module.ExternalBadDir:
			msg = "the working directory does not exist on the device"
		default:
			msg = "the program failed"
		}
	}
	st := s.closing(StatusData{Failed, &Error{"external_" + code, msg}})
	st.inbox = false
	if err := e.advance(ctx, s, st); err != nil {
		return extSettled, err
	}
	return extSettled, nil
}

// inputExternal handles input of an external run that is not working. It
// requires s.mu, like input.
func (e *Engine) inputExternal(ctx context.Context, s *session, in Input) (Status, int64, error) {
	if len(in.ToolResults) > 0 {
		return s.status, s.seq, &StateError{"run is not waiting for a tool result, its tools run on the device"}
	}
	if len(in.Files) > 0 {
		return s.status, s.seq, server.Invalid("this agent cannot read attached files")
	}
	if len(s.extPending) > 0 {
		if len(in.Approvals) == 0 && in.Message != "" {
			// The turn is blocked on its device, so the message waits in the
			// inbox and becomes the next turn when this one ends.
			enqueue, err := json.Marshal(inboxData{userData: userData{Content: in.Message}})
			if err != nil {
				return s.status, s.seq, err
			}
			if err := e.commit(ctx, s, step{status: Waiting, enqueue: enqueue}); err != nil {
				return s.status, s.seq, err
			}
			return Waiting, s.seq, nil
		}
		ext, ok := e.externalOffer()
		if !ok {
			return s.status, s.seq, server.Invalid("external agents are not available on this server")
		}
		for _, a := range in.Approvals {
			if _, waiting := s.extPending[a.CallID]; !waiting {
				return s.status, s.seq, &StateError{fmt.Sprintf("run is not waiting for an approval of call %q", a.CallID)}
			}
		}
		if len(in.Approvals) == 0 {
			return s.status, s.seq, &StateError{"run is still waiting for an approval"}
		}
		for _, a := range in.Approvals {
			permit := s.extPending[a.CallID]
			turn := permit.Turn
			if turn == "" {
				turn = s.extTurn
			}
			dctx, stop := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
			err := ext.Decide(dctx, s.cfg.By, turn, permit.Request, a.Approved)
			stop()
			if err != nil {
				return s.status, s.seq, err
			}
		}
		var drafts []draft
		for _, a := range in.Approvals {
			drafts = append(drafts, draft{approvalEvent, a})
		}
		drafts = append(drafts, draft{StatusEvent, StatusData{Status: Running}})
		var enqueue json.RawMessage
		if in.Message != "" {
			var err error
			if enqueue, err = json.Marshal(inboxData{userData: userData{Content: in.Message}}); err != nil {
				return s.status, s.seq, err
			}
		}
		if err := e.commit(ctx, s, step{drafts: drafts, status: Running, enqueue: enqueue}); err != nil {
			return s.status, s.seq, err
		}
		seq := s.seq
		e.start(s, false)
		return Running, seq, nil
	}
	if s.status == Waiting {
		return s.status, s.seq, &StateError{"run is still waiting for an approval"}
	}
	if len(in.Approvals) > 0 {
		return s.status, s.seq, &StateError{fmt.Sprintf("run is not waiting for an approval of call %q", in.Approvals[0].CallID)}
	}
	if in.Message == "" {
		return s.status, s.seq, &StateError{"run is not waiting for input"}
	}
	drafts := []draft{{userEvent, userData{Content: in.Message}}, {StatusEvent, StatusData{Status: Running}}}
	if err := e.commit(ctx, s, step{drafts: drafts, status: Running}); err != nil {
		return s.status, s.seq, err
	}
	seq := s.seq
	e.start(s, false)
	return Running, seq, nil
}
