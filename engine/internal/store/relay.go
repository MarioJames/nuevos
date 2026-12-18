package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Relay is one run's way to the model relay.
type Relay struct {
	RunID     string
	Tenant    string
	Subject   string
	Model     string
	ExpiresAt time.Time
	Status    string
	Usage     Usage
}

// PutRelay stores the hash of a run's relay token. A later token replaces the
// earlier one and keeps the usage counters.
func (s *Store) PutRelay(ctx context.Context, r Relay, hash []byte) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO runs.relays (run_id, tenant, subject, model, token_hash, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (run_id) DO UPDATE SET tenant = EXCLUDED.tenant, subject = EXCLUDED.subject,
			model = EXCLUDED.model, token_hash = EXCLUDED.token_hash, expires_at = EXCLUDED.expires_at`,
		r.RunID, r.Tenant, r.Subject, r.Model, hash, r.ExpiresAt)
	return err
}

// RelayByToken returns the relay row that matches a token hash, with the status
// of its run.
func (s *Store) RelayByToken(ctx context.Context, hash []byte) (Relay, error) {
	var r Relay
	err := s.pool.QueryRow(ctx, `SELECT r.run_id, r.tenant, r.subject, r.model, r.expires_at,
		runs.status, r.input_tokens, r.cached_tokens, r.output_tokens
		FROM runs.relays r JOIN runs.runs ON runs.id = r.run_id WHERE r.token_hash = $1`, hash).
		Scan(&r.RunID, &r.Tenant, &r.Subject, &r.Model, &r.ExpiresAt, &r.Status,
			&r.Usage.InputTokens, &r.Usage.CachedTokens, &r.Usage.OutputTokens)
	if errors.Is(err, pgx.ErrNoRows) {
		return Relay{}, ErrNotFound
	}
	r.ExpiresAt = r.ExpiresAt.UTC()
	return r, err
}

// AddRelayUsage adds tokens to the counters of a run's relay.
func (s *Store) AddRelayUsage(ctx context.Context, runID string, u Usage) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs.relays SET input_tokens = input_tokens + $2,
		cached_tokens = cached_tokens + $3, output_tokens = output_tokens + $4 WHERE run_id = $1`,
		runID, u.InputTokens, u.CachedTokens, u.OutputTokens)
	return err
}

// RelayUsage returns the tokens counted for a run's relay, zero without a row.
func (s *Store) RelayUsage(ctx context.Context, runID string) (Usage, error) {
	var u Usage
	err := s.pool.QueryRow(ctx, `SELECT input_tokens, cached_tokens, output_tokens FROM runs.relays WHERE run_id = $1`, runID).
		Scan(&u.InputTokens, &u.CachedTokens, &u.OutputTokens)
	if errors.Is(err, pgx.ErrNoRows) {
		return Usage{}, nil
	}
	return u, err
}
