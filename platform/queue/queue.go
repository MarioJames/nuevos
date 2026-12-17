// Package queue runs the background work of modules on River. A module sees
// only module.Work. Each module has its own queue, so a process takes only the
// work of modules that are on in it.
package queue

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/riverqueue/river/rivertype"

	"github.com/MarioJames/nuevos/module"
)

const (
	schema = "platform"
	// Every process reports this often. Without a report for this long it counts
	// as dead and others take its work, as with the lease of a run.
	beat = 5 * time.Second
	dead = 15 * time.Second
	// Work that hangs in a living process is taken after this long. It must
	// exceed every Timeout.
	hung = 10 * time.Minute
)

type args struct {
	Name   string          `json:"name"`
	Tenant string          `json:"tenant"`
	Data   json.RawMessage `json:"data"`
}

func (args) Kind() string { return "module" }

type Queue struct {
	pool  *pgxpool.Pool
	works map[string]map[string]module.Work // module, name
	c     *river.Client[pgx.Tx]
	id    string
	stop  context.CancelFunc // ends the reports
	gone  chan struct{}
	Retry func(attempt int) time.Duration
}

func New(pool *pgxpool.Pool) *Queue {
	return &Queue{pool: pool, works: map[string]map[string]module.Work{}, Retry: func(n int) time.Duration { return 10 * time.Second << n }}
}

func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	m, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{Schema: schema, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(46001)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS platform;
			CREATE TABLE IF NOT EXISTS platform.processes (id text PRIMARY KEY, seen_at timestamptz NOT NULL);
			CREATE TABLE IF NOT EXISTS platform.timers (module text, work text, next_at timestamptz NOT NULL, PRIMARY KEY (module, work))`); err != nil {
			return err
		}
		_, err := m.MigrateTx(ctx, tx, rivermigrate.DirectionUp, nil)
		return err
	})
}

// Register must come before Start.
func (q *Queue) Register(name string, works map[string]module.Work) error {
	for n, w := range works {
		if w.Timeout >= hung {
			return fmt.Errorf("work %s.%s: the timeout must stay below %s", name, n, hung)
		}
		if w.Every != 0 && w.Every < beat {
			return fmt.Errorf("work %s.%s: Every must be at least %s", name, n, beat)
		}
	}
	q.works[name] = works
	return nil
}

func (q *Queue) Start(ctx context.Context, withWork bool) (err error) {
	q.id = rand.Text()
	// Taking over is done by release. River would hand out the same row again,
	// and then a process that was only frozen could save its result as well.
	cfg := &river.Config{Schema: schema, FetchCooldown: 5 * time.Millisecond, RescueStuckJobsAfter: 1000 * time.Hour, ID: q.id, RetryPolicy: q, Logger: slog.New(slog.NewJSONHandler(logs{}, &slog.HandlerOptions{Level: slog.LevelWarn}))}
	if withWork {
		cfg.Workers, cfg.Queues = river.NewWorkers(), map[string]river.QueueConfig{}
		river.AddWorker(cfg.Workers, &worker{q: q})
		for name, works := range q.works {
			if len(works) > 0 {
				cfg.Queues[name] = river.QueueConfig{MaxWorkers: 8}
			}
		}
	}
	if q.c, err = river.NewClient(riverpgxv5.New(q.pool), cfg); err != nil || len(cfg.Queues) == 0 {
		return err
	}
	if err := q.report(ctx); err != nil {
		return err
	}
	work, stop := context.WithCancel(context.WithoutCancel(ctx)) // Stop ends it
	q.stop, q.gone = stop, make(chan struct{})
	go q.watch(work)
	return q.c.Start(context.WithoutCancel(ctx))
}

// Stop takes nothing new and lets running work finish until ctx ends.
func (q *Queue) Stop(ctx context.Context) {
	if q.stop == nil {
		return
	}
	if q.c.Stop(ctx) != nil {
		last, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = q.c.StopAndCancel(last)
	}
	q.stop()
	<-q.gone
	// Whatever is left can be taken at once.
	last, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = q.pool.Exec(last, `DELETE FROM platform.processes WHERE id = $1`, q.id)
}

func (q *Queue) report(ctx context.Context) error {
	_, err := q.pool.Exec(ctx, `INSERT INTO platform.processes VALUES ($1, now()) ON CONFLICT (id) DO UPDATE SET seen_at = now()`, q.id)
	return err
}

func (q *Queue) watch(ctx context.Context) {
	defer close(q.gone)
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(beat):
		}
		if err := q.report(ctx); err != nil {
			slog.Warn("queue: report failed", "error", err)
			continue
		}
		// After a break of its own, such as a database restart, a process cannot
		// tell who is dead: the others may not have reported again yet.
		steady := time.Since(last) < 2*beat
		last = time.Now()
		if steady {
			if err := q.release(ctx); err != nil {
				slog.Warn("queue: release failed", "error", err)
			}
		}
		if err := q.ring(ctx); err != nil {
			slog.Warn("queue: timers failed", "error", err)
		}
	}
}

// ring adds the work whose time has come. Every process tries; the row lets one
// through. Work of the round before that is not done yet is not added again.
func (q *Queue) ring(ctx context.Context) error {
	for name, works := range q.works {
		for n, w := range works {
			if w.Every == 0 {
				continue
			}
			err := pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
				tag, err := tx.Exec(ctx, `INSERT INTO platform.timers AS t VALUES ($1, $2, now() + $3::interval)
					ON CONFLICT (module, work) DO UPDATE SET next_at = EXCLUDED.next_at WHERE t.next_at <= now()`, name, n, w.Every)
				if err != nil || tag.RowsAffected() == 0 {
					return err
				}
				var busy bool
				err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM platform.river_job WHERE queue = $1 AND args ->> 'name' = $2 AND state IN ('available', 'running', 'retryable', 'scheduled'))`, name, n).Scan(&busy)
				if err != nil || busy {
					return err
				}
				return q.Add(ctx, tx, name, n, "", nil)
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// release frees the work of dead processes. It gets a new number, so nothing
// the old process still does to it can count. The first time it starts again at
// once. After that it waits, because the work itself may be what kills. The last
// attempt only tells the module, so it does not wait.
func (q *Queue) release(ctx context.Context) error {
	rows, _ := q.pool.Query(ctx, `
		UPDATE platform.river_job j SET id = nextval(pg_get_serial_sequence('platform.river_job', 'id')), state = 'available',
			scheduled_at = now() + CASE WHEN attempt < 2 OR attempt >= max_attempts - 1 THEN interval '0' ELSE interval '10 seconds' * 2 ^ least(attempt, 8) END
		WHERE state = 'running' AND (attempted_at < now() - $1::interval OR NOT EXISTS (
			SELECT FROM platform.processes p WHERE p.id = j.attempted_by[cardinality(j.attempted_by)] AND p.seen_at > now() - $2::interval))
		RETURNING queue, args ->> 'name', attempt`, hung, dead)
	var module, name string
	var attempt int
	_, err := pgx.ForEachRow(rows, []any{&module, &name, &attempt}, func() error {
		slog.Warn("work taken from a dead process", "module", module, "work", name, "attempt", attempt)
		return nil
	})
	if err != nil {
		return err
	}
	_, err = q.pool.Exec(ctx, `DELETE FROM platform.processes WHERE seen_at < now() - interval '1 hour'`)
	return err
}

func (q *Queue) NextRetry(job *rivertype.JobRow) time.Time {
	return time.Now().Add(q.Retry(len(job.Errors)))
}

// Add puts work in the module's queue, in the transaction of the change behind it.
func (q *Queue) Add(ctx context.Context, tx pgx.Tx, to, name, tenant string, data any) error {
	w, ok := q.works[to][name]
	if !ok {
		return fmt.Errorf("module %s has no work %q", to, name)
	}
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	// One attempt more than asked for: it only reports the failure, because an
	// attempt that ends with its process reports nothing itself.
	_, err = q.c.InsertTx(ctx, tx, args{name, tenant, b}, &river.InsertOpts{Queue: to, MaxAttempts: attempts(w) + 1})
	return err
}

// Publish adds a fact for every enabled module that receives it.
func (q *Queue) Publish(ctx context.Context, tx pgx.Tx, topic, tenant string, data any) error {
	for _, name := range slices.Sorted(maps.Keys(q.works)) {
		if _, ok := q.works[name][topic]; ok {
			if err := q.Add(ctx, tx, name, topic, tenant, data); err != nil {
				return err
			}
		}
	}
	return nil
}

func attempts(w module.Work) int {
	if w.Attempts > 0 {
		return w.Attempts
	}
	return 8
}

type worker struct {
	river.WorkerDefaults[args]
	q *Queue
}

func (w *worker) Timeout(j *river.Job[args]) time.Duration {
	if t := w.q.works[j.Queue][j.Args.Name].Timeout; t > 0 {
		return t
	}
	return time.Minute
}

func (w *worker) Work(ctx context.Context, j *river.Job[args]) error {
	work, ok := w.q.works[j.Queue][j.Args.Name]
	if !ok {
		return fmt.Errorf("module %s has no work %q", j.Queue, j.Args.Name)
	}
	t := module.Task{Tenant: j.Args.Tenant, Data: j.Args.Data, Attempt: j.Attempt}
	if j.Attempt > attempts(work) {
		return w.giveUp(ctx, j, work, t, errors.New("processing was interrupted too often"))
	}
	err := w.try(ctx, j, work, t)
	if err == nil || ctx.Err() != nil && context.Cause(ctx) != context.DeadlineExceeded {
		return err
	}
	slog.Warn("work failed", "module", j.Queue, "work", j.Args.Name, "tenant", t.Tenant, "attempt", t.Attempt, "error", err)
	if j.Attempt == attempts(work) {
		return w.giveUp(context.WithoutCancel(ctx), j, work, t, err)
	}
	return err
}

func (w *worker) try(ctx context.Context, j *river.Job[args], work module.Work, t module.Task) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	save, err := work.Run(ctx, t)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, w.q.pool, func(tx pgx.Tx) error {
		if save != nil {
			if err := save(ctx, tx); err != nil {
				return err
			}
		}
		_, err := river.JobCompleteTx[*riverpgxv5.Driver](ctx, tx, j)
		return err
	})
}

// giveUp tells the module and keeps the work as discarded, with its errors.
func (w *worker) giveUp(ctx context.Context, j *river.Job[args], work module.Work, t module.Task, cause error) error {
	if work.GaveUp != nil {
		if err := pgx.BeginFunc(ctx, w.q.pool, func(tx pgx.Tx) error { return work.GaveUp(ctx, tx, t, cause) }); err != nil {
			return err
		}
	}
	return river.JobCancel(cause)
}

type logs struct{}

func (logs) Write(b []byte) (int, error) { slog.Warn("queue", "detail", string(b)); return len(b), nil }
