package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
)

var ErrNoFile = errors.New("file not found")

// PutFile keeps a file of a person. Without a run it is removed after a day,
// unless a message mentions it before that.
func (s *Store) PutFile(ctx context.Context, tenant, subject, runID string, f module.File, data []byte) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO runs.files (id, tenant, subject, name, type, data) VALUES ($1, $2, $3, $4, $5, $6)`,
			f.ID, tenant, subject, f.Name, f.Type, data); err != nil || runID == "" {
			return err
		}
		return link(ctx, tx, runID, []string{f.ID})
	})
}

const fileColumns = `f.id, f.name, f.type, length(f.data)::bigint`

// File returns a file that this person may see. An empty subject may see all.
func (s *Store) File(ctx context.Context, tenant, subject, id string) (f module.File, data []byte, err error) {
	err = s.pool.QueryRow(ctx, `SELECT `+fileColumns+`, f.data FROM runs.files f WHERE id = $1 AND tenant = $2 AND ($3 = '' OR subject = $3)`,
		id, tenant, subject).Scan(&f.ID, &f.Name, &f.Type, &f.Size, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNoFile
	}
	return f, data, err
}

// FileInfo describes the files that exist and that this person may see, in the given order.
func (s *Store) FileInfo(ctx context.Context, tenant, subject string, ids []string) ([]module.File, error) {
	return s.files(ctx, `SELECT `+fileColumns+` FROM unnest($1::text[]) WITH ORDINALITY w(id, n) JOIN runs.files f ON f.id = w.id
		WHERE tenant = $2 AND ($3 = '' OR subject = $3) ORDER BY n`, ids, tenant, subject)
}

// FilesOf lists the files that were sent to a run or made in it, oldest first.
func (s *Store) FilesOf(ctx context.Context, tenant, subject, runID string) ([]module.File, error) {
	return s.files(ctx, `SELECT `+fileColumns+` FROM runs.run_files l JOIN runs.files f ON f.id = l.file_id
		WHERE l.run_id = $1 AND tenant = $2 AND ($3 = '' OR subject = $3) ORDER BY f.created_at, f.id`, runID, tenant, subject)
}

func (s *Store) files(ctx context.Context, sql string, args ...any) ([]module.File, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[module.File])
}

// DropUnusedFiles removes files that nobody sent within a day.
func (s *Store) DropUnusedFiles(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM runs.files f WHERE created_at < now() - interval '1 day'
		AND NOT EXISTS (SELECT FROM runs.run_files WHERE file_id = f.id)`)
	return err
}

// Contents returns the data of the files that still exist.
func (s *Store) Contents(ctx context.Context, ids []string) (map[string][]byte, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, data FROM runs.files WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	var id string
	var data []byte
	_, err = pgx.ForEachRow(rows, []any{&id, &data}, func() error {
		out[id], data = data, nil
		return nil
	})
	return out, err
}
