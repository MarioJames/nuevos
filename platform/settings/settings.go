// Package settings keeps the configuration in the database: one row per
// section, "platform", "runs" or the name of a module. A module is on when its
// section exists. Every change is announced, so running processes pick it up.
package settings

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Platform is the section of the program itself.
const Platform = "platform"

const channel = "nuevos_settings"

func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(46004)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS platform;
			CREATE TABLE IF NOT EXISTS platform.settings (
				section text PRIMARY KEY, value jsonb NOT NULL, updated_at timestamptz NOT NULL DEFAULT now())`)
		return err
	})
}

type Section struct {
	Name      string
	Value     json.RawMessage
	UpdatedAt time.Time
}

func List(ctx context.Context, db *pgxpool.Pool) ([]Section, error) {
	rows, _ := db.Query(ctx, `SELECT section, value, updated_at FROM platform.settings ORDER BY section`)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Section])
}

// All returns the sections as one JSON object.
func All(ctx context.Context, db *pgxpool.Pool) (map[string]json.RawMessage, error) {
	list, err := List(ctx, db)
	out := map[string]json.RawMessage{}
	for _, s := range list {
		out[s.Name] = s.Value
	}
	return out, err
}

func Set(ctx context.Context, tx pgx.Tx, section string, value json.RawMessage) error {
	if _, err := tx.Exec(ctx, `INSERT INTO platform.settings (section, value) VALUES ($1, $2)
		ON CONFLICT (section) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, section, value); err != nil {
		return err
	}
	return Changed(ctx, tx)
}

func Unset(ctx context.Context, tx pgx.Tx, section string) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM platform.settings WHERE section = $1`, section)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	return true, Changed(ctx, tx)
}

// Changed announces a change when the transaction commits, also one of a secret.
func Changed(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, '')`, channel)
	return err
}

// Watch calls changed after every announced change, one call for changes that
// come close together, and once after a lost connection, since a change may
// have been missed meanwhile. It returns when ctx ends.
func Watch(ctx context.Context, db *pgxpool.Pool, changed func()) {
	missed := false
	for ctx.Err() == nil {
		err := listen(ctx, db, func() {
			if missed {
				missed = false
				changed()
			}
		}, changed)
		if ctx.Err() != nil {
			return
		}
		slog.Warn("settings: not listening for changes", "error", err)
		missed = true
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

func listen(ctx context.Context, db *pgxpool.Pool, ready, changed func()) error {
	conn, err := db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	defer conn.Conn().Close(context.Background()) // never back into the pool while listening
	if _, err := conn.Exec(ctx, `LISTEN `+channel); err != nil {
		return err
	}
	ready()
	for {
		if _, err := conn.Conn().WaitForNotification(ctx); err != nil {
			return err
		}
		// Changes come in groups, such as a secret and then the section using it.
		quiet, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		for {
			if _, err := conn.Conn().WaitForNotification(quiet); err != nil {
				break
			}
		}
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		changed()
	}
}
