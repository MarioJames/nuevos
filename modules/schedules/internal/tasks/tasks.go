// Package tasks keeps schedules and starts runs for them at set times.
package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// Start is one planned or asked-for start of a task.
type Start struct {
	At    time.Time `json:"at"`
	RunID string    `json:"run_id"`
	Error string    `json:"error"`
}

// Task is a schedule as callers see it. It never carries identity.
type Task struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Cron         string          `json:"cron"`
	Timezone     string          `json:"timezone"`
	Request      json.RawMessage `json:"request"`
	Active       bool            `json:"active"`
	PausedReason string          `json:"paused_reason"`
	NextAt       *time.Time      `json:"next_at"`
	LastStart    *Start          `json:"last_start"`
	CreatedAt    time.Time       `json:"created_at"`
}

type taskRow struct {
	ID           string
	Name         string
	Cron         string
	Timezone     string
	Request      json.RawMessage
	Active       bool
	PausedReason string
	NextAt       *time.Time
	CreatedAt    time.Time
	LastAt       *time.Time
	LastRunID    string
	LastError    string
}

func (r taskRow) task() Task {
	t := Task{ID: r.ID, Name: r.Name, Cron: r.Cron, Timezone: r.Timezone, Request: r.Request,
		Active: r.Active, PausedReason: r.PausedReason, NextAt: r.NextAt, CreatedAt: r.CreatedAt}
	if r.LastAt != nil {
		t.LastStart = &Start{At: *r.LastAt, RunID: r.LastRunID, Error: r.LastError}
	}
	return t
}

const maxTasks = 100

type Service struct {
	DB      *pgxpool.Pool
	Enqueue module.Publish
	Offers  *module.Offers
}

func (s *Service) runner() (module.Runner, bool) {
	return module.Find[module.Runner](s.Offers)
}

func (s *Service) notices() (module.Notices, bool) {
	if s.Offers == nil {
		return nil, false
	}
	return module.Find[module.Notices](s.Offers)
}

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

func parseCron(spec string) (cron.Schedule, error) {
	if strings.Contains(spec, "=") {
		return nil, server.Invalid("cron must not contain '='")
	}
	sched, err := parser.Parse(spec)
	if err != nil {
		return nil, server.Invalid("cron is not valid: " + err.Error())
	}
	return sched, nil
}

func loadZone(name string) (*time.Location, error) {
	if name == "" {
		return nil, server.Invalid("timezone is required")
	}
	if name == "Local" {
		return nil, server.Invalid("timezone must not be Local")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, server.Invalid("timezone is not valid")
	}
	return loc, nil
}

// parseSchedule checks a cron expression and a timezone for a new schedule.
func parseSchedule(spec, zone string) (cron.Schedule, *time.Location, error) {
	sched, err := parseCron(spec)
	if err != nil {
		return nil, nil, err
	}
	loc, err := loadZone(zone)
	if err != nil {
		return nil, nil, err
	}
	if sched.Next(time.Now().In(loc)).IsZero() {
		return nil, nil, server.Invalid("cron never runs")
	}
	return sched, loc, nil
}

func nextAfter(sched cron.Schedule, loc *time.Location, after time.Time) time.Time {
	return sched.Next(after.In(loc))
}

// A person sees only their own tasks. A backend (no subject) sees all of them.
const taskSelect = `SELECT t.id, t.name, t.cron, t.timezone, t.request, t.active, t.paused_reason,
		t.next_at, t.created_at, last.at, coalesce(last.run_id, ''), coalesce(last.error, '')
	FROM schedules.tasks t
	LEFT JOIN LATERAL (SELECT s.at, s.run_id, s.error FROM schedules.starts s
		WHERE s.tenant = t.tenant AND s.task_id = t.id ORDER BY s.at DESC LIMIT 1) last ON true`

func (s *Service) get(ctx context.Context, tenant, subject, id string) (Task, error) {
	rows, _ := s.DB.Query(ctx, taskSelect+` WHERE t.tenant = $1 AND t.id = $2 AND ($3 = '' OR t.created_by = $3)`, tenant, id, subject)
	row, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[taskRow])
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, server.NotFound("task")
	}
	if err != nil {
		return Task{}, err
	}
	return row.task(), nil
}

func (s *Service) list(ctx context.Context, tenant, subject string, p server.Page) (server.List[Task], error) {
	var l server.List[Task]
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM schedules.tasks WHERE tenant = $1 AND ($2 = '' OR created_by = $2)`, tenant, subject).Scan(&l.Total); err != nil {
		return l, err
	}
	rows, _ := s.DB.Query(ctx, taskSelect+` WHERE t.tenant = $1 AND ($2 = '' OR t.created_by = $2)
		ORDER BY t.created_at DESC, t.id DESC LIMIT $3 OFFSET $4`, tenant, subject, p.Size, p.Offset())
	qr, err := pgx.CollectRows(rows, pgx.RowToStructByPos[taskRow])
	if err != nil {
		return l, err
	}
	l.Items = []Task{}
	for _, r := range qr {
		l.Items = append(l.Items, r.task())
	}
	return l, nil
}

func (s *Service) starts(ctx context.Context, tenant, subject, id string, p server.Page) (server.List[Start], error) {
	var l server.List[Start]
	if _, err := s.get(ctx, tenant, subject, id); err != nil {
		return l, err
	}
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM schedules.starts WHERE tenant = $1 AND task_id = $2`, tenant, id).Scan(&l.Total); err != nil {
		return l, err
	}
	rows, _ := s.DB.Query(ctx, `SELECT at, run_id, error FROM schedules.starts WHERE tenant = $1 AND task_id = $2
		ORDER BY at DESC LIMIT $3 OFFSET $4`, tenant, id, p.Size, p.Offset())
	var err error
	l.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Start])
	if err != nil {
		return l, err
	}
	if l.Items == nil {
		l.Items = []Start{}
	}
	return l, nil
}

func (s *Service) put(ctx context.Context, me *server.Caller, in *putTask) (Task, error) {
	sched, loc, err := parseSchedule(in.Body.Cron, in.Body.Timezone)
	if err != nil {
		return Task{}, err
	}
	by, creator := me.Identity, me.Subject
	var owner string
	var stored server.Identity
	err = s.DB.QueryRow(ctx, `SELECT created_by, identity FROM schedules.tasks WHERE tenant = $1 AND id = $2`, me.Tenant, in.ID).Scan(&owner, &stored)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var n int
		if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM schedules.tasks WHERE tenant = $1 AND created_by = $2`, me.Tenant, creator).Scan(&n); err != nil {
			return Task{}, err
		}
		if n >= maxTasks {
			return Task{}, server.Conflict(fmt.Sprintf("there can be at most %d schedules per person", maxTasks))
		}
	case err != nil:
		return Task{}, err
	case me.Subject == "" && owner != "": // it stays the person's, with the person's rights
		by, creator = stored, owner
	}
	runner, ok := s.runner()
	if !ok {
		return Task{}, errors.New("runs are not available")
	}
	if err := runner.Check(ctx, by, in.Body.Request); err != nil {
		return Task{}, err
	}
	var next *time.Time
	if in.Body.active() {
		n := nextAfter(sched, loc, time.Now())
		next = &n
	}
	tag, err := s.DB.Exec(ctx, `
		INSERT INTO schedules.tasks AS t (tenant, id, created_by, name, cron, timezone, request, identity, active, paused_reason, next_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, '', $10)
		ON CONFLICT (tenant, id) DO UPDATE SET name = EXCLUDED.name, cron = EXCLUDED.cron, timezone = EXCLUDED.timezone,
			request = EXCLUDED.request, identity = EXCLUDED.identity, active = EXCLUDED.active, next_at = EXCLUDED.next_at,
			paused_reason = CASE WHEN EXCLUDED.active THEN '' ELSE t.paused_reason END, updated_at = now()
		WHERE t.created_by = EXCLUDED.created_by`,
		me.Tenant, in.ID, creator, in.Body.Name, in.Body.Cron, in.Body.Timezone, in.Body.Request, by, in.Body.active(), next)
	if err != nil {
		return Task{}, err
	}
	if tag.RowsAffected() == 0 {
		return Task{}, server.Conflict("this id is taken")
	}
	return s.get(ctx, me.Tenant, me.Subject, in.ID)
}

func (s *Service) remove(ctx context.Context, me *server.Caller, id string) error {
	tag, err := s.DB.Exec(ctx, `DELETE FROM schedules.tasks WHERE tenant = $1 AND id = $2 AND ($3 = '' OR created_by = $3)`,
		me.Tenant, id, me.Subject)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return server.NotFound("task")
	}
	return nil
}

type startPayload struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Manual bool      `json:"manual,omitempty"`
}

func (s *Service) startNow(ctx context.Context, me *server.Caller, id string) error {
	at := time.Now().UTC().Truncate(time.Microsecond)
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schedules.tasks WHERE tenant = $1 AND id = $2 AND ($3 = '' OR created_by = $3))`,
			me.Tenant, id, me.Subject).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return server.NotFound("task")
		}
		return s.Enqueue(ctx, tx, "start", me.Tenant, startPayload{ID: id, At: at, Manual: true})
	})
}

type dueTask struct {
	Tenant   string
	ID       string
	Cron     string
	Timezone string
	NextAt   time.Time
}

// Plan advances the next time of due tasks and queues one start for each, so
// times missed while the program was down start once, not once per miss.
func (s *Service) Plan(ctx context.Context, t module.Task) (module.Save, error) {
	return func(ctx context.Context, tx pgx.Tx) error {
		var now time.Time
		if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
			return err
		}
		rows, _ := tx.Query(ctx, `SELECT tenant, id, cron, timezone, next_at FROM schedules.tasks
			WHERE active AND next_at <= $1 ORDER BY next_at, tenant, id LIMIT 200 FOR UPDATE SKIP LOCKED`, now)
		due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[dueTask])
		if err != nil {
			return err
		}
		for _, d := range due {
			sched, err := parseCron(d.Cron)
			if err != nil {
				return err
			}
			loc, err := loadZone(d.Timezone)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE schedules.tasks SET next_at = $3, updated_at = now() WHERE tenant = $1 AND id = $2`,
				d.Tenant, d.ID, nextAfter(sched, loc, now)); err != nil {
				return err
			}
			if err := s.Enqueue(ctx, tx, "start", d.Tenant, startPayload{ID: d.ID, At: d.NextAt}); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM schedules.starts WHERE at < $1`, now.Add(-90*24*time.Hour))
		return err
	}, nil
}

func runID(tenant, id string, at time.Time) string {
	h := sha256.New()
	h.Write([]byte(tenant))
	h.Write([]byte{0})
	h.Write([]byte(id))
	h.Write([]byte{0})
	h.Write([]byte(at.UTC().Format(time.RFC3339Nano)))
	return "run_" + hex.EncodeToString(h.Sum(nil))[:26]
}

// StartTask starts one run for a planned or asked-for start.
func (s *Service) StartTask(ctx context.Context, t module.Task) (module.Save, error) {
	var p startPayload
	if err := json.Unmarshal(t.Data, &p); err != nil {
		return nil, err
	}
	var identity server.Identity
	var request json.RawMessage
	var active bool
	err := s.DB.QueryRow(ctx, `SELECT identity, request, active FROM schedules.tasks WHERE tenant = $1 AND id = $2`, t.Tenant, p.ID).
		Scan(&identity, &request, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // deleted
	}
	if err != nil {
		return nil, err
	}
	if !active && !p.Manual {
		return nil, nil
	}
	runner, ok := s.runner()
	if !ok {
		return nil, fmt.Errorf("runs are not available")
	}
	id := runID(t.Tenant, p.ID, p.At)
	err = runner.Start(ctx, identity, id, request)
	if err == nil {
		return func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO schedules.starts (tenant, task_id, at, run_id, error)
				VALUES ($1, $2, $3, $4, '') ON CONFLICT (tenant, task_id, at) DO NOTHING`, t.Tenant, p.ID, p.At, id)
			return err
		}, nil
	}
	if refused, ok := errors.AsType[*server.Error](err); ok {
		msg := refused.Detail.Message
		return func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO schedules.starts (tenant, task_id, at, run_id, error)
				VALUES ($1, $2, $3, '', $4) ON CONFLICT (tenant, task_id, at) DO NOTHING`, t.Tenant, p.ID, p.At, msg); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE schedules.tasks SET active = false, next_at = NULL, paused_reason = $3, updated_at = now()
				WHERE tenant = $1 AND id = $2`, t.Tenant, p.ID, msg)
			return err
		}, nil
	}
	return nil, err // tried again; see StartGaveUp
}

// Status handles the fact "runs.status" for runs that a schedule started.
// Facts can arrive twice and out of order; only a newer seq counts.
func (s *Service) Status(ctx context.Context, t module.Task) (module.Save, error) {
	var fact module.RunStatus
	if err := json.Unmarshal(t.Data, &fact); err != nil {
		return nil, err
	}
	if fact.RunID == "" {
		return nil, nil
	}
	return func(ctx context.Context, tx pgx.Tx) error {
		var taskID, name, subject string
		var at time.Time
		var seq int64
		err := tx.QueryRow(ctx, `SELECT s.task_id, s.at, s.seq, t.name, t.created_by
			FROM schedules.starts s JOIN schedules.tasks t ON t.tenant = s.tenant AND t.id = s.task_id
			WHERE s.tenant = $1 AND s.run_id = $2`, t.Tenant, fact.RunID).Scan(&taskID, &at, &seq, &name, &subject)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // not started by a schedule
		}
		if err != nil {
			return err
		}
		if fact.Seq <= seq {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE schedules.starts SET seq = $4
			WHERE tenant = $1 AND task_id = $2 AND at = $3 AND seq < $4`, t.Tenant, taskID, at, fact.Seq)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		n, ok := s.notices()
		if !ok {
			return nil
		}
		key := "schedules/" + taskID
		switch fact.Status {
		case "waiting", "completed", "failed":
			kind := fact.Status
			if kind == "completed" {
				kind = "done"
			}
			return n.Notify(ctx, tx, t.Tenant, module.Notice{Subject: subject, Key: key, Kind: kind, Title: name, Href: "/schedules"})
		}
		return n.Settle(ctx, tx, t.Tenant, subject, key)
	}, nil
}

// StartGaveUp records a start that could not be made. The task stays active.
func (s *Service) StartGaveUp(ctx context.Context, tx pgx.Tx, t module.Task, cause error) error {
	var p startPayload
	if err := json.Unmarshal(t.Data, &p); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO schedules.starts (tenant, task_id, at, run_id, error)
		SELECT $1, $2, $3, '', 'could not be started: the server had a problem'
		WHERE EXISTS (SELECT 1 FROM schedules.tasks WHERE tenant = $1 AND id = $2)
		ON CONFLICT (tenant, task_id, at) DO NOTHING`, t.Tenant, p.ID, p.At)
	return err
}
