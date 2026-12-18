// Package store persists runs as an append-only event log in Postgres.
package store

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/postgres"
)

//go:embed migrations/*.sql
var migrations embed.FS

var (
	ErrNotFound = errors.New("run not found")
	ErrExists   = errors.New("run exists already")
	// ErrConflict means another writer moved the run on or took over its lease.
	ErrConflict = errors.New("run was changed by another writer")
	// ErrQueued means a run cannot end yet: messages wait in its inbox.
	ErrQueued = errors.New("messages are waiting")
)

// Lease is how long a run stays with an instance that stopped renewing it.
const Lease = 15 * time.Second

type Event struct {
	Seq  int64           `json:"seq"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type Usage struct {
	InputTokens  int64 `json:"input_tokens"`
	CachedTokens int64 `json:"cached_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

type Run struct {
	ID        string
	Tenant    string
	Subject   string // who started it, empty for a backend
	Status    string
	Config    json.RawMessage
	LastSeq   int64
	Queued    int // messages in the inbox
	Usage     Usage
	CreatedAt time.Time
}

type Store struct {
	pool *pgxpool.Pool
	// Publish tells modules about a new status, in the transaction that stores
	// it. Nil when no module wants to know.
	Publish func(ctx context.Context, tx pgx.Tx, tenant string, s module.RunStatus) error
}

// Migrations belong to the schema "runs".
func Migrations() embed.FS { return migrations }

func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Open connects to Postgres and applies pending migrations.
func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := postgres.Open(ctx, url, 0, "runs", migrations)
	if err != nil {
		return nil, err
	}
	return New(pool), nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Pool() *pgxpool.Pool { return s.pool }

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Create stores a new run that already belongs to owner. It shares the files of
// the run from, when that is not empty.
func (s *Store) Create(ctx context.Context, run Run, owner string, events []Event, files []string, from string, tell module.RunStatus) error {
	seqs, types, data := columns(events)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `WITH r AS (
			INSERT INTO runs.runs (id, tenant, subject, status, config, created_at, last_seq, lease_owner, lease_until)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now() + $9::interval) RETURNING id)
			INSERT INTO runs.events (run_id, seq, type, data)
			SELECT r.id, e.* FROM r, unnest($10::bigint[], $11::text[], $12::json[]) e`,
			run.ID, run.Tenant, run.Subject, run.Status, run.Config, run.CreatedAt, run.LastSeq, owner, Lease,
			seqs, types, data); err != nil {
			return err
		}
		if from != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO runs.run_files SELECT $1, file_id FROM runs.run_files WHERE run_id = $2`, run.ID, from); err != nil {
				return err
			}
		}
		if err := link(ctx, tx, run.ID, files); err != nil || s.Publish == nil {
			return err
		}
		return s.Publish(ctx, tx, run.Tenant, tell)
	})
	if e, ok := errors.AsType[*pgconn.PgError](err); ok && e.Code == "23505" {
		return ErrExists
	}
	return err
}

// Change is one atomic step of a run.
type Change struct {
	RunID string
	// Seq and Owner describe the state the writer believes in. Owner is empty
	// for a run that nobody is working on.
	Seq   int64
	Owner string
	// NextOwner holds the lease afterwards. Empty releases it.
	NextOwner string
	Status    string
	Events    []Event
	Usage     Usage
	Taken     []int64  // messages from the inbox that are among the events
	Files     []string // files that the events mention
	// Enqueue adds this to the inbox, for the loop to take at its next step.
	Enqueue json.RawMessage
	// Drain refuses with ErrQueued while the inbox has more than Taken, also
	// for a run that keeps working or waits.
	Drain bool
	// Tell is set when the status is a new one.
	Tell   *module.RunStatus
	Tenant string
}

// Append writes the events and the resulting run state at once, and returns how
// many messages wait in the inbox. With ErrConflict, when the run has moved on,
// and with ErrQueued nothing has changed.
func (s *Store) Append(ctx context.Context, c Change) (queued int, err error) {
	if tell := c.Tell != nil && s.Publish != nil; tell || len(c.Files) > 0 {
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if queued, err = write(ctx, tx, c); err != nil {
				return err
			}
			if err := link(ctx, tx, c.RunID, c.Files); err != nil || !tell {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT input_tokens, cached_tokens, output_tokens FROM runs.runs WHERE id = $1`, c.RunID).
				Scan(&c.Tell.InputTokens, &c.Tell.CachedTokens, &c.Tell.OutputTokens); err != nil {
				return err
			}
			return s.Publish(ctx, tx, c.Tenant, *c.Tell)
		})
		return queued, err
	}
	return write(ctx, s.pool, c)
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func write(ctx context.Context, db querier, c Change) (queued int, err error) {
	seqs, types, data := columns(c.Events)
	err = db.QueryRow(ctx, `WITH r AS (
		UPDATE runs.runs SET status = $4, last_seq = $5,
			lease_owner = nullif($6::text, ''),
			lease_until = CASE WHEN $6::text <> '' THEN now() + $7::interval END,
			cancel_requested = cancel_requested AND $6::text <> '',
			queued = queued - cardinality($14::bigint[]) + ($15::json IS NOT NULL)::int,
			input_tokens = input_tokens + $8, cached_tokens = cached_tokens + $9, output_tokens = output_tokens + $10
		WHERE id = $1 AND last_seq = $2 AND coalesce(lease_owner, '') = $3
			AND (($4 IN ('running', 'waiting') AND NOT $16::bool) OR queued = cardinality($14::bigint[]))
		RETURNING id, queued),
	taken AS (DELETE FROM runs.inbox i USING r WHERE i.run_id = r.id AND i.id = ANY($14)),
	enqueued AS (INSERT INTO runs.inbox (run_id, data) SELECT r.id, $15 FROM r WHERE $15::json IS NOT NULL),
	added AS (INSERT INTO runs.events (run_id, seq, type, data)
		SELECT r.id, e.* FROM r, unnest($11::bigint[], $12::text[], $13::json[]) e)
	SELECT queued FROM r`,
		c.RunID, c.Seq, c.Owner, c.Status, c.Seq+int64(len(c.Events)), c.NextOwner, Lease,
		c.Usage.InputTokens, c.Usage.CachedTokens, c.Usage.OutputTokens, seqs, types, data, append([]int64{}, c.Taken...), nullJSON(c.Enqueue), c.Drain).Scan(&queued)
	if !errors.Is(err, pgx.ErrNoRows) {
		return queued, err
	}
	var same bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM runs.runs WHERE id = $1 AND last_seq = $2 AND coalesce(lease_owner, '') = $3)`,
		c.RunID, c.Seq, c.Owner).Scan(&same); err != nil {
		return 0, err
	}
	if same {
		return 0, ErrQueued
	}
	return 0, ErrConflict
}

func nullJSON(b json.RawMessage) *string {
	if b == nil {
		return nil
	}
	v := string(b)
	return &v
}

func link(ctx context.Context, tx pgx.Tx, runID string, files []string) error {
	if len(files) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO runs.run_files SELECT $1, id FROM runs.files WHERE id = ANY($2) ON CONFLICT DO NOTHING`, runID, files)
	return err
}

// ErrNotOpen means that a decision names a call that does not wait for one.
var ErrNotOpen = errors.New("the call does not wait for a decision")

// Queue keeps a message, or decisions on deferred calls, for a run that is
// working. It reports false when the run is not.
func (s *Store) Queue(ctx context.Context, tenant, runID string, data json.RawMessage, files, calls []string) (lastSeq int64, ok bool, err error) {
	if len(calls) == 0 {
		err = s.pool.QueryRow(ctx, `WITH r AS (UPDATE runs.runs SET queued = queued + 1 WHERE id = $1 AND tenant = $2 AND status = 'running' RETURNING id, last_seq),
		added AS (INSERT INTO runs.inbox (run_id, data) SELECT id, $3 FROM r),
		linked AS (INSERT INTO runs.run_files SELECT r.id, f.id FROM r, runs.files f WHERE f.id = ANY($4) ON CONFLICT DO NOTHING)
		SELECT last_seq FROM r`, runID, tenant, data, files).Scan(&lastSeq)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		return lastSeq, err == nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The lock puts decisions on the same run in order, so only the first one counts.
		err := tx.QueryRow(ctx, `SELECT last_seq FROM runs.runs WHERE id = $1 AND tenant = $2 AND status = 'running' FOR UPDATE`,
			runID, tenant).Scan(&lastSeq)
		if err != nil {
			return err
		}
		var closed int
		// A call waits for a decision from its deferral on, until a decision or notice follows.
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM unnest($2::text[]) c
			LEFT JOIN LATERAL (SELECT max(seq) AS at FROM runs.events
				WHERE run_id = $1 AND type = 'deferred' AND data->>'call_id' = c) d ON true
			WHERE d.at IS NULL
				OR EXISTS (SELECT FROM runs.events WHERE run_id = $1 AND seq > d.at AND type IN ('approval', 'notice') AND data->>'call_id' = c)
				OR EXISTS (SELECT FROM runs.inbox i, json_array_elements(coalesce(i.data->'approvals', '[]'::json)) a
					WHERE i.run_id = $1 AND a->>'call_id' = c)`, runID, calls).Scan(&closed); err != nil {
			return err
		}
		if closed > 0 {
			return ErrNotOpen
		}
		if _, err := tx.Exec(ctx, `INSERT INTO runs.inbox (run_id, data) VALUES ($1, $2)`, runID, data); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE runs.runs SET queued = queued + 1 WHERE id = $1`, runID); err != nil {
			return err
		}
		return link(ctx, tx, runID, files)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return lastSeq, err == nil, err
}

type Queued struct {
	ID   int64
	Data json.RawMessage
}

// Inbox returns the messages that wait, oldest first.
func (s *Store) Inbox(ctx context.Context, runID string) ([]Queued, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, data FROM runs.inbox WHERE run_id = $1 ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Queued])
}

func columns(events []Event) (seqs []int64, types, data []string) {
	for _, e := range events {
		seqs, types, data = append(seqs, e.Seq), append(types, e.Type), append(data, string(e.Data))
	}
	return seqs, types, data
}

// Delete removes a run with everything that belongs only to it.
func (s *Store) Delete(ctx context.Context, id string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var files []string
		if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(file_id), '{}') FROM runs.run_files WHERE run_id = $1`, id).Scan(&files); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM runs.runs WHERE id = $1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM runs.files f WHERE id = ANY($1) AND NOT EXISTS (SELECT FROM runs.run_files WHERE file_id = f.id)`, files)
		return err
	})
}

// Renew extends the leases owner still holds and returns their run IDs. A run
// that is missing from the answer was taken over.
func (s *Store) Renew(ctx context.Context, owner string, ids []string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `UPDATE runs.runs SET lease_until = now() + $3::interval
		WHERE id = ANY($2) AND lease_owner = $1 RETURNING id`, owner, ids, Lease)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

type Claim struct{ ID, Tenant string }

// ClaimExpired takes over running runs whose owner disappeared.
func (s *Store) ClaimExpired(ctx context.Context, owner string, limit int) ([]Claim, error) {
	rows, err := s.pool.Query(ctx, `UPDATE runs.runs SET lease_owner = $1, lease_until = now() + $2::interval
		WHERE id IN (SELECT id FROM runs.runs WHERE status = 'running' AND lease_until < now()
			ORDER BY lease_until LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING id, tenant`, owner, Lease, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Claim])
}

// Release lets any instance take over everything owner still holds.
func (s *Store) Release(ctx context.Context, owner string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE runs.runs SET lease_until = now() WHERE lease_owner = $1 AND status = 'running'`, owner)
	return err
}

// RequestCancel flags a run that another instance is working on.
func (s *Store) RequestCancel(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE runs.runs SET cancel_requested = true
		WHERE id = $1 AND status = 'running' AND NOT cancel_requested`, id)
	return err
}

// CancelRequests returns the flagged runs that owner works on.
func (s *Store) CancelRequests(ctx context.Context, owner string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM runs.runs WHERE cancel_requested AND lease_owner = $1`, owner)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *Store) Run(ctx context.Context, tenant, id string) (Run, error) {
	r := Run{ID: id, Tenant: tenant}
	err := s.pool.QueryRow(ctx, `SELECT subject, status, config, last_seq, queued, input_tokens, cached_tokens, output_tokens, created_at
		FROM runs.runs WHERE id = $1 AND tenant = $2`, id, tenant).
		Scan(&r.Subject, &r.Status, &r.Config, &r.LastSeq, &r.Queued, &r.Usage.InputTokens, &r.Usage.CachedTokens, &r.Usage.OutputTokens, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	r.CreatedAt = r.CreatedAt.UTC()
	return r, err
}

// Events returns the events after the given sequence number, oldest first.
// Callers check tenant ownership through Run first.
func (s *Store) Events(ctx context.Context, runID string, after int64) ([]Event, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT seq, type, data FROM runs.events WHERE run_id = $1 AND seq > $2 ORDER BY seq`, runID, after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Event])
}

// EventsOf returns the events of some types, oldest first.
func (s *Store) EventsOf(ctx context.Context, runID string, types ...string) ([]Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT seq, type, data FROM runs.events WHERE run_id = $1 AND type = ANY($2) ORDER BY seq`, runID, types)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Event])
}

// LastEvent returns the newest event of a type, or nil when there is none.
func (s *Store) LastEvent(ctx context.Context, runID, typ string) (*Event, error) {
	var e Event
	err := s.pool.QueryRow(ctx,
		`SELECT seq, type, data FROM runs.events WHERE run_id = $1 AND type = $2 ORDER BY seq DESC LIMIT 1`, runID, typ).
		Scan(&e.Seq, &e.Type, &e.Data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}
