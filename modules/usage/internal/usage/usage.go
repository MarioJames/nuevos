// Package usage counts what runs use and answers the usage summary.
package usage

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
)

type Service struct {
	DB  *pgxpool.Pool
	Now func() time.Time // arrival time; nil uses time.Now
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Status handles the fact "runs.status". Token counts are cumulative from the
// start of the run, so only the increase since the last handled fact is added.
func (s *Service) Status(ctx context.Context, t module.Task) (module.Save, error) {
	var fact module.RunStatus
	if err := json.Unmarshal(t.Data, &fact); err != nil {
		return nil, err
	}
	if fact.RunID == "" {
		return nil, nil
	}
	return func(ctx context.Context, tx pgx.Tx) error {
		// Insert first and lock the existing row afterwards: two facts for one
		// run wait for each other, and the loser sees the committed totals.
		tag, err := tx.Exec(ctx, `INSERT INTO usage.runs
			(tenant, run_id, seq, input_tokens, cached_tokens, output_tokens, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, now())
			ON CONFLICT (tenant, run_id) DO NOTHING`,
			t.Tenant, fact.RunID, fact.Seq, fact.InputTokens, fact.CachedTokens, fact.OutputTokens)
		if err != nil {
			return err
		}
		runs := tag.RowsAffected()
		var prevIn, prevCached, prevOut int64
		if runs == 0 {
			var seq int64
			if err := tx.QueryRow(ctx, `SELECT seq, input_tokens, cached_tokens, output_tokens
				FROM usage.runs WHERE tenant = $1 AND run_id = $2 FOR UPDATE`, t.Tenant, fact.RunID).
				Scan(&seq, &prevIn, &prevCached, &prevOut); err != nil {
				return err
			}
			if fact.Seq <= seq {
				return nil
			}
			if _, err := tx.Exec(ctx, `UPDATE usage.runs
				SET seq = $3, input_tokens = $4, cached_tokens = $5, output_tokens = $6, updated_at = now()
				WHERE tenant = $1 AND run_id = $2`,
				t.Tenant, fact.RunID, fact.Seq, fact.InputTokens, fact.CachedTokens, fact.OutputTokens); err != nil {
				return err
			}
		}
		in, cached, out := fact.InputTokens-prevIn, fact.CachedTokens-prevCached, fact.OutputTokens-prevOut
		if runs == 0 && in == 0 && cached == 0 && out == 0 {
			return nil
		}
		now := s.now().UTC()
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		_, err = tx.Exec(ctx, `INSERT INTO usage.days
			(tenant, day, subject, model, agent, runs, input_tokens, cached_tokens, output_tokens)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (tenant, day, subject, model, agent) DO UPDATE SET
				runs = usage.days.runs + EXCLUDED.runs,
				input_tokens = usage.days.input_tokens + EXCLUDED.input_tokens,
				cached_tokens = usage.days.cached_tokens + EXCLUDED.cached_tokens,
				output_tokens = usage.days.output_tokens + EXCLUDED.output_tokens`,
			t.Tenant, day, fact.Subject, fact.Model, fact.Agent, runs, in, cached, out)
		return err
	}, nil
}

// ModelUsage handles the fact "runs.usage": a call that was not a run, such
// as naming a conversation, used these tokens under its model. It adds no run.
func (s *Service) ModelUsage(ctx context.Context, t module.Task) (module.Save, error) {
	var fact module.ModelUsage
	if err := json.Unmarshal(t.Data, &fact); err != nil {
		return nil, err
	}
	if fact.InputTokens == 0 && fact.CachedTokens == 0 && fact.OutputTokens == 0 {
		return nil, nil
	}
	return func(ctx context.Context, tx pgx.Tx) error {
		now := s.now().UTC()
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		_, err := tx.Exec(ctx, `INSERT INTO usage.days
			(tenant, day, subject, model, agent, runs, input_tokens, cached_tokens, output_tokens)
			VALUES ($1, $2, $3, $4, '', 0, $5, $6, $7)
			ON CONFLICT (tenant, day, subject, model, agent) DO UPDATE SET
				runs = usage.days.runs + EXCLUDED.runs,
				input_tokens = usage.days.input_tokens + EXCLUDED.input_tokens,
				cached_tokens = usage.days.cached_tokens + EXCLUDED.cached_tokens,
				output_tokens = usage.days.output_tokens + EXCLUDED.output_tokens`,
			t.Tenant, day, fact.Subject, fact.Model, fact.InputTokens, fact.CachedTokens, fact.OutputTokens)
		return err
	}, nil
}

// Cleanup removes the per-run totals that have not changed for 90 days. A fact
// arriving afterwards for such a run counts its whole total again, which is
// acceptable after 90 days.
func (s *Service) Cleanup(ctx context.Context, t module.Task) (module.Save, error) {
	return func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM usage.runs WHERE updated_at < now() - interval '90 days'`)
		return err
	}, nil
}
