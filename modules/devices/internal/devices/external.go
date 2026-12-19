package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// kindAgent is the kind of a call that carries one turn of a coding program.
const kindAgent = "agent"

const (
	// agentGoneAge is how long a device may unseen for an open turn to end
	// with an offline error. It is longer than onlineAge, so a brief gap
	// between streams does not end a turn.
	agentGoneAge = 2 * time.Minute
	// agentPollEvery is how often Events re-reads stored events when no
	// note came, like waitResult does for a call result.
	agentPollEvery = time.Second
	// agentCallLifetime is the deadline stored for an agent call. Agent
	// turns do not end at their deadline: Expire leaves them to the checks
	// in finishAgentIfDue, this only keeps the column far away.
	agentCallLifetime = 30 * 24 * time.Hour
	// cancelMessage and offlineMessage are the words a person sees when the
	// server itself ends a turn.
	cancelMessage  = "the turn was cancelled"
	offlineMessage = "the device went offline"
	deviceOffline  = "the device is offline; start nuevos-device on it to run the program there"
)

// Limits for one event a device posts. The output follows what a device run
// shows; the rest only stop absurd values, the body limit is the real bound.
const (
	maxAgentOutput  = 30000
	maxAgentText    = 256 << 10
	maxAgentInput   = 256 << 10
	maxAgentMessage = 16 << 10
	maxAgentField   = 1000
	maxAgentCode    = 128
)

// Coding programs this module can run on a paired device.
const (
	programClaudeCode  = "claude-code"
	programCodex       = "codex"
	programOpenCode    = "opencode"
	programAntigravity = "antigravity"
)

var externalPrograms = []module.ExternalProgram{
	{
		Name:      programClaudeCode,
		Title:     "Claude Code",
		Auth:      []string{module.AuthSubscription, module.AuthAPI},
		Protocols: []string{"anthropic"},
		Asks:      true,
	},
	{
		Name:      programCodex,
		Title:     "Codex",
		Auth:      []string{module.AuthSubscription, module.AuthAPI},
		Protocols: []string{"responses"},
		Asks:      true,
	},
	{
		Name:      programOpenCode,
		Title:     "OpenCode",
		Auth:      []string{module.AuthSubscription, module.AuthAPI},
		Protocols: []string{"anthropic", "chat", "responses"},
		Asks:      true,
	},
	{
		Name:      programAntigravity,
		Title:     "Antigravity",
		Auth:      []string{module.AuthSubscription},
		Protocols: []string{},
		Asks:      false,
	},
}

// Compile-time check that the service offers module.External.
var _ module.External = (*Service)(nil)

// Programs lists the coding programs this module can run on a device.
// It returns copies so callers cannot change the declared table.
func (*Service) Programs() []module.ExternalProgram {
	out := make([]module.ExternalProgram, len(externalPrograms))
	for i, p := range externalPrograms {
		p.Auth = slices.Clone(p.Auth)
		p.Protocols = slices.Clone(p.Protocols)
		out[i] = p
	}
	return out
}

// cancelTimeout is how long a cancelled turn may stay open before the
// server ends it itself.
func (s *Service) cancelTimeout() time.Duration {
	if s.CancelTimeout > 0 {
		return s.CancelTimeout
	}
	return 30 * time.Second
}

// agentEventKey is the hub payload that wakes Events waiting on one turn.
func agentEventKey(id string) string { return "agent:" + id }

// notifyAgentEvent tells every instance that a turn has a new event.
func notifyAgentEvent(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, devicesChannel, agentEventKey(id))
	return err
}

// splitAgentID divides a turn id of the engine, "<run id>:<turn seq>", into
// the run and call columns the calls table holds.
func splitAgentID(id string) (string, string) {
	if i := strings.LastIndex(id, ":"); i > 0 && i < len(id)-1 {
		return id[:i], id[i+1:]
	}
	return id, ""
}

// Begin starts one turn on the device of by, or ends it at once with an
// offline error when the device is not there. A second Begin with the same
// id starts nothing.
func (s *Service) Begin(ctx context.Context, by server.Identity, id string, turn module.ExternalTurn) error {
	if strings.TrimSpace(id) == "" {
		return server.Invalid("id is required")
	}
	if strings.TrimSpace(turn.Device) == "" {
		return server.Invalid("device is required")
	}
	input, err := json.Marshal(turn)
	if err != nil {
		return err
	}
	notFound := ""
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var tenant, subject string
		err := tx.QueryRow(ctx, `SELECT tenant, subject FROM devices.calls WHERE id = $1 FOR UPDATE`, id).Scan(&tenant, &subject)
		if err == nil {
			if tenant != by.Tenant || subject != by.Subject {
				notFound = "turn"
			}
			return nil // this id already has its call, whichever its state
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var online bool
		err = tx.QueryRow(ctx, `SELECT seen_at IS NOT NULL AND seen_at > now() - interval '45 seconds'
			FROM devices.devices WHERE tenant = $1 AND id = $2 AND subject = $3`,
			by.Tenant, turn.Device, by.Subject).Scan(&online)
		if errors.Is(err, pgx.ErrNoRows) {
			notFound = "device"
			return nil
		}
		if err != nil {
			return err
		}
		runID, callID := splitAgentID(id)
		tag, err := tx.Exec(ctx, `INSERT INTO devices.calls
			(tenant, id, device_id, run_id, call_id, subject, kind, input, deadline)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (id) DO NOTHING`,
			by.Tenant, id, turn.Device, runID, callID, by.Subject, kindAgent, input,
			time.Now().Add(agentCallLifetime))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			// Lost a race with another Begin of the same id; it counts as
			// the one Begin unless it belongs to somebody else.
			err := tx.QueryRow(ctx, `SELECT tenant, subject FROM devices.calls WHERE id = $1`, id).Scan(&tenant, &subject)
			if err == nil && (tenant != by.Tenant || subject != by.Subject) {
				notFound = "turn"
			}
			return err
		}
		if !online {
			ev := module.ExternalEvent{Seq: 1, Type: module.ExternalError, Code: module.ExternalOffline, Message: deviceOffline}
			if err := insertAgentEventTx(ctx, tx, by.Tenant, id, ev); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE devices.calls SET output = '', error = $3, done_at = now()
				WHERE tenant = $1 AND id = $2`, by.Tenant, id, deviceOffline); err != nil {
				return err
			}
			if err := notifyAgentEvent(ctx, tx, id); err != nil {
				return err
			}
			return notifyDone(ctx, tx, id)
		}
		return notifyDevice(ctx, tx, turn.Device)
	})
	if notFound != "" {
		return server.NotFound(notFound)
	}
	return err
}

// Events returns the stored events of a turn after the given seq, waiting
// up to wait for one. Waiting is woken by the same notes that wake a call
// result; the events are also re-read every agentPollEvery.
func (s *Service) Events(ctx context.Context, by server.Identity, id string, after int64, wait time.Duration) ([]module.ExternalEvent, error) {
	if strings.TrimSpace(id) == "" {
		return nil, server.Invalid("id is required")
	}
	if after < 0 {
		after = 0
	}
	sub := s.callsHub().subscribe(agentEventKey(id))
	defer func() { s.callsHub().unsubscribe(sub) }()
	var timer *time.Timer
	var waitDone <-chan time.Time
	if wait > 0 {
		timer = time.NewTimer(wait)
		waitDone = timer.C
		defer timer.Stop()
	}
	poll := time.NewTicker(agentPollEvery)
	defer poll.Stop()
	checkedDue := false
	for {
		events, done, err := s.readAgentEvents(ctx, by, id, after)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		if len(events) > 0 {
			return events, nil
		}
		if done {
			return nil, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !checkedDue {
			// A turn the device will never answer ends here, so the caller
			// waiting in this loop sees its last event instead of hanging.
			checkedDue = true
			if err := s.finishAgentIfDue(ctx, by.Tenant, id); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, err
			}
			continue
		}
		if wait <= 0 {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-waitDone:
			return nil, nil
		case <-poll.C:
			checkedDue = false
		case _, open := <-sub.c:
			if !open {
				sub = s.callsHub().subscribe(agentEventKey(id))
			}
			checkedDue = false
		}
	}
}

// readAgentEvents returns the events after the given seq and whether the
// turn is finished. A turn of another person is not found.
func (s *Service) readAgentEvents(ctx context.Context, by server.Identity, id string, after int64) ([]module.ExternalEvent, bool, error) {
	var subject string
	var done bool
	err := s.DB.QueryRow(ctx, `SELECT subject, done_at IS NOT NULL FROM devices.calls
		WHERE tenant = $1 AND id = $2 AND kind = $3`, by.Tenant, id, kindAgent).Scan(&subject, &done)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && subject != by.Subject) {
		return nil, false, server.NotFound("turn")
	}
	if err != nil {
		return nil, false, err
	}
	rows, _ := s.DB.Query(ctx, `SELECT data FROM devices.agent_events
		WHERE tenant = $1 AND call_id = $2 AND seq > $3 ORDER BY seq`, by.Tenant, id, after)
	defer rows.Close()
	var events []module.ExternalEvent
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, false, err
		}
		var ev module.ExternalEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return nil, false, err
		}
		events = append(events, ev)
	}
	return events, done, rows.Err()
}

// Decide stores the answer to one permission request of a turn, once, and
// tells the device. A finished turn takes no decision.
func (s *Service) Decide(ctx context.Context, by server.Identity, id, request string, allow bool) error {
	if strings.TrimSpace(id) == "" {
		return server.Invalid("id is required")
	}
	request = strings.ReplaceAll(request, "\x00", "")
	if request == "" {
		return server.Invalid("request is required")
	}
	if len(request) > maxAgentField {
		return server.Invalid(fmt.Sprintf("request may have at most %d bytes", maxAgentField))
	}
	notFound := false
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var device string
		var doneAt *time.Time
		err := tx.QueryRow(ctx, `SELECT device_id, done_at FROM devices.calls
			WHERE tenant = $1 AND id = $2 AND subject = $3 AND kind = $4`,
			by.Tenant, id, by.Subject, kindAgent).Scan(&device, &doneAt)
		if errors.Is(err, pgx.ErrNoRows) {
			notFound = true
			return nil
		}
		if err != nil {
			return err
		}
		if doneAt != nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO devices.agent_decisions (tenant, call_id, request, allow)
			VALUES ($1, $2, $3, $4) ON CONFLICT (tenant, call_id, request) DO NOTHING`,
			by.Tenant, id, request, allow); err != nil {
			return err
		}
		return notifyDevice(ctx, tx, device)
	})
	if notFound {
		return server.NotFound("turn")
	}
	return err
}

// Cancel marks a turn cancelled and tells the device. The server ends the
// turn itself when the device does not answer within the cancel timeout,
// so a caller never waits forever; the goroutine here is only the fast
// path, Events and Expire check the same thing.
func (s *Service) Cancel(ctx context.Context, by server.Identity, id string) error {
	if strings.TrimSpace(id) == "" {
		return server.Invalid("id is required")
	}
	notFound := false
	cancelled := false
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var device string
		var doneAt *time.Time
		err := tx.QueryRow(ctx, `SELECT device_id, done_at FROM devices.calls
			WHERE tenant = $1 AND id = $2 AND subject = $3 AND kind = $4`,
			by.Tenant, id, by.Subject, kindAgent).Scan(&device, &doneAt)
		if errors.Is(err, pgx.ErrNoRows) {
			notFound = true
			return nil
		}
		if err != nil {
			return err
		}
		if doneAt != nil {
			return nil
		}
		cancelled = true
		if _, err := tx.Exec(ctx, `UPDATE devices.calls SET cancelled_at = COALESCE(cancelled_at, now())
			WHERE tenant = $1 AND id = $2`, by.Tenant, id); err != nil {
			return err
		}
		return notifyDevice(ctx, tx, device)
	})
	if notFound {
		return server.NotFound("turn")
	}
	if err != nil {
		return err
	}
	if cancelled {
		tenant := by.Tenant
		go func() {
			timer := time.NewTimer(s.cancelTimeout())
			defer timer.Stop()
			<-timer.C
			ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			_ = s.finishAgentIfDue(ctx, tenant, id)
		}()
	}
	return nil
}

// finishAgentIfDue ends an open agent turn the device will not finish on
// its own: a cancelled turn whose grace passed, or a turn whose device has
// not been seen for agentGoneAge. The first ending wins, like everywhere.
func (s *Service) finishAgentIfDue(ctx context.Context, tenant, id string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var device string
		var kind string
		var doneAt, cancelledAt *time.Time
		err := tx.QueryRow(ctx, `SELECT device_id, kind, done_at, cancelled_at FROM devices.calls
			WHERE tenant = $1 AND id = $2 FOR UPDATE`, tenant, id).Scan(&device, &kind, &doneAt, &cancelledAt)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (doneAt != nil || kind != kindAgent)) {
			return nil
		}
		if err != nil {
			return err
		}
		now := time.Now()
		if cancelledAt != nil && !cancelledAt.Add(s.cancelTimeout()).After(now) {
			return finishAgentTurnTx(ctx, tx, tenant, id, module.ExternalEvent{
				Type: module.ExternalError, Code: module.ExternalCancelled, Message: cancelMessage,
			})
		}
		var seenAt *time.Time
		err = tx.QueryRow(ctx, `SELECT seen_at FROM devices.devices WHERE tenant = $1 AND id = $2`,
			tenant, device).Scan(&seenAt)
		deviceGone := errors.Is(err, pgx.ErrNoRows) || (err == nil && (seenAt == nil || seenAt.Before(now.Add(-agentGoneAge))))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if deviceGone {
			return finishAgentTurnTx(ctx, tx, tenant, id, module.ExternalEvent{
				Type: module.ExternalError, Code: module.ExternalOffline, Message: offlineMessage,
			})
		}
		return nil
	})
}

// finishDueAgentTurns runs finishAgentIfDue for every open agent turn.
func (s *Service) finishDueAgentTurns(ctx context.Context) error {
	rows, _ := s.DB.Query(ctx, `SELECT tenant, id FROM devices.calls
		WHERE kind = $1 AND done_at IS NULL`, kindAgent)
	type turnRef struct {
		Tenant string
		ID     string
	}
	turns, err := pgx.CollectRows(rows, pgx.RowToStructByPos[turnRef])
	if err != nil {
		return err
	}
	for _, turn := range turns {
		if err := s.finishAgentIfDue(ctx, turn.Tenant, turn.ID); err != nil {
			return err
		}
	}
	return nil
}

// finishAgentTurnTx stores the last event of a turn and finishes its call,
// and wakes whoever waits for it. The caller holds the call row or has
// just made it, and the call is still open.
func finishAgentTurnTx(ctx context.Context, tx pgx.Tx, tenant, id string, ev module.ExternalEvent) error {
	stored, err := insertNextAgentEventTx(ctx, tx, tenant, id, ev)
	if err != nil {
		return err
	}
	output, errText := agentResultColumns(stored)
	if _, err := tx.Exec(ctx, `UPDATE devices.calls SET output = $3, error = $4, done_at = now()
		WHERE tenant = $1 AND id = $2 AND kind = $5 AND done_at IS NULL`,
		tenant, id, output, errText, kindAgent); err != nil {
		return err
	}
	if err := notifyAgentEvent(ctx, tx, id); err != nil {
		return err
	}
	return notifyDone(ctx, tx, id)
}

// agentResultColumns is what a finished agent call holds in the output and
// error columns other calls use for their result.
func agentResultColumns(ev module.ExternalEvent) (string, string) {
	switch ev.Type {
	case module.ExternalDone:
		return ev.Text, ""
	case module.ExternalError:
		msg := ev.Message
		if msg == "" {
			msg = ev.Code
		}
		return "", msg
	default:
		return "", ""
	}
}

// insertAgentEventTx stores one event whose seq the caller set.
func insertAgentEventTx(ctx context.Context, tx pgx.Tx, tenant, callID string, ev module.ExternalEvent) error {
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO devices.agent_events (tenant, call_id, seq, type, data)
		VALUES ($1, $2, $3, $4, $5)`, tenant, callID, ev.Seq, ev.Type, raw)
	return err
}

// insertNextAgentEventTx stores an event with the next free seq of the turn
// and returns it as stored.
func insertNextAgentEventTx(ctx context.Context, tx pgx.Tx, tenant, callID string, ev module.ExternalEvent) (module.ExternalEvent, error) {
	var last int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) FROM devices.agent_events
		WHERE tenant = $1 AND call_id = $2`, tenant, callID).Scan(&last); err != nil {
		return module.ExternalEvent{}, err
	}
	ev.Seq = last + 1
	ev = cleanAgentEvent(ev)
	if err := insertAgentEventTx(ctx, tx, tenant, callID, ev); err != nil {
		return module.ExternalEvent{}, err
	}
	return ev, nil
}

var agentEventTypes = map[string]bool{
	module.ExternalText:       true,
	module.ExternalTool:       true,
	module.ExternalResult:     true,
	module.ExternalPermission: true,
	module.ExternalSession:    true,
	module.ExternalDone:       true,
	module.ExternalError:      true,
}

// cleanAgentEvent removes NUL characters, which PostgreSQL text cannot hold.
func cleanAgentEvent(ev module.ExternalEvent) module.ExternalEvent {
	strip := func(s string) string { return strings.ReplaceAll(s, "\x00", "") }
	ev.Text = strip(ev.Text)
	ev.ID = strip(ev.ID)
	ev.Name = strip(ev.Name)
	ev.Input = strip(ev.Input)
	ev.Output = strip(ev.Output)
	ev.Request = strip(ev.Request)
	ev.Session = strip(ev.Session)
	ev.Code = strip(ev.Code)
	ev.Message = strip(ev.Message)
	return ev
}

// validateAgentEvent checks the type and the sizes of one event a device
// posts, before any of a batch is stored.
func validateAgentEvent(ev module.ExternalEvent) error {
	if ev.Seq < 1 {
		return fmt.Errorf("event seq must be at least 1")
	}
	if !agentEventTypes[ev.Type] {
		return fmt.Errorf("event type %q is not known", ev.Type)
	}
	if len(ev.Output) > maxAgentOutput {
		return fmt.Errorf("event output may have at most %d bytes", maxAgentOutput)
	}
	if len(ev.Text) > maxAgentText {
		return fmt.Errorf("event text may have at most %d bytes", maxAgentText)
	}
	if len(ev.Input) > maxAgentInput {
		return fmt.Errorf("event input may have at most %d bytes", maxAgentInput)
	}
	if len(ev.Message) > maxAgentMessage {
		return fmt.Errorf("event message may have at most %d bytes", maxAgentMessage)
	}
	if len(ev.ID) > maxAgentField || len(ev.Name) > maxAgentField ||
		len(ev.Request) > maxAgentField || len(ev.Session) > maxAgentField {
		return fmt.Errorf("event id, name, request and session may have at most %d bytes each", maxAgentField)
	}
	if len(ev.Code) > maxAgentCode {
		return fmt.Errorf("event code may have at most %d bytes", maxAgentCode)
	}
	if ev.InputTokens < 0 || ev.CachedTokens < 0 || ev.OutputTokens < 0 {
		return fmt.Errorf("event tokens must not be negative")
	}
	return nil
}
