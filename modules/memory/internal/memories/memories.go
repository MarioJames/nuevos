// Package memories keeps what assistants remember about each person.
package memories

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/server"
)

const (
	maxMemories = 200
	maxText     = 500
	briefMax    = 8_000
)

// Memory is one remembered fact or preference. It never carries identity.
type Memory struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Settings tells whether memory is on for a person.
type Settings struct {
	Enabled bool `json:"enabled"`
}

type Service struct {
	DB *pgxpool.Pool
}

const columns = `id, text, created_at, updated_at`

func newID() string { return "m_" + strings.ToLower(rand.Text()) }

func limitExceeded() *server.Error {
	return server.Conflict("there are already 200 memories for this person; delete one before adding another")
}

// cleanText makes a memory one line, because the model reads one line for each,
// and checks its length in characters.
func cleanText(raw string) (string, error) {
	text := strings.Join(strings.Fields(raw), " ")
	if strings.ContainsRune(text, '\x00') {
		return "", server.Invalid("text must not contain NUL characters")
	}
	if n := utf8.RuneCountInString(text); n < 1 || n > maxText {
		return "", server.Invalid("text must have 1 to 500 characters")
	}
	return text, nil
}

// subjectOf returns the person a write belongs to. A backend names none.
func subjectOf(me *server.Caller) (string, error) {
	if me.Subject == "" {
		return "", server.Invalid("memory belongs to a person; a request without a person cannot change it")
	}
	return me.Subject, nil
}

func (s *Service) count(ctx context.Context, tenant, subject string) (int, error) {
	var n int
	err := s.DB.QueryRow(ctx, `SELECT count(*) FROM memory.memories WHERE tenant = $1 AND subject = $2`, tenant, subject).Scan(&n)
	return n, err
}

func (s *Service) insert(ctx context.Context, tenant, subject, id, text string) (Memory, error) {
	rows, _ := s.DB.Query(ctx, `INSERT INTO memory.memories (tenant, id, subject, text) VALUES ($1, $2, $3, $4) RETURNING `+columns,
		tenant, id, subject, text)
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Memory])
}

func (s *Service) find(ctx context.Context, tenant, subject, id string) (Memory, bool, error) {
	rows, _ := s.DB.Query(ctx, `SELECT `+columns+` FROM memory.memories WHERE tenant = $1 AND subject = $2 AND id = $3`, tenant, subject, id)
	m, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Memory])
	if errors.Is(err, pgx.ErrNoRows) {
		return Memory{}, false, nil
	}
	return m, err == nil, err
}

func (s *Service) update(ctx context.Context, tenant, subject, id, text string) (Memory, bool, error) {
	rows, _ := s.DB.Query(ctx, `UPDATE memory.memories SET text = $4, updated_at = now()
		WHERE tenant = $1 AND subject = $2 AND id = $3 RETURNING `+columns, tenant, subject, id, text)
	m, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Memory])
	if errors.Is(err, pgx.ErrNoRows) {
		return Memory{}, false, nil
	}
	return m, err == nil, err
}

func (s *Service) removeOne(ctx context.Context, tenant, subject, id string) (bool, error) {
	tag, err := s.DB.Exec(ctx, `DELETE FROM memory.memories WHERE tenant = $1 AND subject = $2 AND id = $3`, tenant, subject, id)
	return err == nil && tag.RowsAffected() > 0, err
}

// isOff reports whether the person switched memory off. Only they have a row.
func (s *Service) isOff(ctx context.Context, tenant, subject string) (bool, error) {
	var off bool
	err := s.DB.QueryRow(ctx, `SELECT off FROM memory.people WHERE tenant = $1 AND subject = $2`, tenant, subject).Scan(&off)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return off, err
}

func (s *Service) list(ctx context.Context, tenant, subject, search string, p server.Page) (server.List[Memory], error) {
	var l server.List[Memory]
	const where = ` FROM memory.memories WHERE tenant = $1 AND subject = $2 AND strpos(lower(text), lower($3)) > 0`
	if err := s.DB.QueryRow(ctx, `SELECT count(*)`+where, tenant, subject, search).Scan(&l.Total); err != nil {
		return l, err
	}
	rows, _ := s.DB.Query(ctx, `SELECT `+columns+where+` ORDER BY created_at DESC, id DESC LIMIT $4 OFFSET $5`,
		tenant, subject, search, p.Size, p.Offset())
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Memory])
	if err != nil {
		return l, err
	}
	l.Items = items
	if l.Items == nil {
		l.Items = []Memory{}
	}
	return l, nil
}

func (s *Service) create(ctx context.Context, me *server.Caller, raw string) (Memory, error) {
	subject, err := subjectOf(me)
	if err != nil {
		return Memory{}, err
	}
	text, err := cleanText(raw)
	if err != nil {
		return Memory{}, err
	}
	n, err := s.count(ctx, me.Tenant, subject)
	if err != nil {
		return Memory{}, err
	}
	if n >= maxMemories {
		return Memory{}, limitExceeded()
	}
	return s.insert(ctx, me.Tenant, subject, newID(), text)
}

func (s *Service) change(ctx context.Context, me *server.Caller, id, raw string) (Memory, error) {
	subject, err := subjectOf(me)
	if err != nil {
		return Memory{}, err
	}
	text, err := cleanText(raw)
	if err != nil {
		return Memory{}, err
	}
	m, found, err := s.update(ctx, me.Tenant, subject, id, text)
	if err != nil {
		return Memory{}, err
	}
	if !found {
		return Memory{}, server.NotFound("memory")
	}
	return m, nil
}

func (s *Service) remove(ctx context.Context, me *server.Caller, id string) error {
	subject, err := subjectOf(me)
	if err != nil {
		return err
	}
	found, err := s.removeOne(ctx, me.Tenant, subject, id)
	if err != nil {
		return err
	}
	if !found {
		return server.NotFound("memory")
	}
	return nil
}

func (s *Service) removeAll(ctx context.Context, me *server.Caller) error {
	subject, err := subjectOf(me)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `DELETE FROM memory.memories WHERE tenant = $1 AND subject = $2`, me.Tenant, subject)
	return err
}

func (s *Service) settings(ctx context.Context, tenant, subject string) (Settings, error) {
	off, err := s.isOff(ctx, tenant, subject)
	if err != nil {
		return Settings{}, err
	}
	return Settings{Enabled: !off}, nil
}

func (s *Service) setSettings(ctx context.Context, me *server.Caller, enabled *bool) (Settings, error) {
	subject, err := subjectOf(me)
	if err != nil {
		return Settings{}, err
	}
	if enabled == nil {
		return Settings{}, server.Invalid("enabled is required")
	}
	if *enabled {
		_, err = s.DB.Exec(ctx, `DELETE FROM memory.people WHERE tenant = $1 AND subject = $2`, me.Tenant, subject)
	} else {
		_, err = s.DB.Exec(ctx, `INSERT INTO memory.people (tenant, subject, off) VALUES ($1, $2, true)
			ON CONFLICT (tenant, subject) DO UPDATE SET off = true`, me.Tenant, subject)
	}
	if err != nil {
		return Settings{}, err
	}
	return Settings{Enabled: *enabled}, nil
}
