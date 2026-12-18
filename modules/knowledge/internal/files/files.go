// Package files manages uploaded sources and publishes them to the knowledge index.
package files

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/embed"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/index"
	"github.com/MarioJames/nuevos/server"
)

type File struct {
	ID         string    `json:"id"`
	Collection string    `json:"collection"`
	Title      string    `json:"title"`
	Status     string    `json:"status" enum:"processing,ready,failed"`
	Version    int64     `json:"version"`
	Error      *string   `json:"error,omitempty"`
	CreatedBy  string    `json:"created_by"`
	UpdatedAt  time.Time `json:"updated_at"`
}

const columns = `id, collection, title, status, version, error, created_by, updated_at`

type Service struct {
	DB      *pgxpool.Pool
	Embed   *embed.Client
	Enqueue module.Publish
	Signal  func(ctx context.Context, tx pgx.Tx, tenant, subject string) error
}

// Close releases the PDF pool started for conversions.
func (s *Service) Close() {
	closePDFPool()
}

type version struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

// put stores one upload as the next version and queues it. The version that
// was published before stays searchable until the new one is ready.
func (s *Service) put(ctx context.Context, me *server.Caller, in *upload) (f File, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var creator string
		err := tx.QueryRow(ctx, `SELECT created_by FROM knowledge.collections WHERE tenant = $1 AND id = $2 FOR UPDATE`, me.Tenant, in.Collection).Scan(&creator)
		if errors.Is(err, pgx.ErrNoRows) {
			return server.Invalid("unknown knowledge base: create it first, then upload the file into it")
		}
		if err != nil {
			return err
		}
		if me.Owner != "" && creator != me.Owner {
			return server.NotFound("collection")
		}
		rows, _ := tx.Query(ctx, `
			INSERT INTO knowledge.files (tenant, id, collection, title, content_type, content, created_by, version, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 1, 'processing')
			ON CONFLICT (tenant, id) DO UPDATE SET collection = EXCLUDED.collection, title = EXCLUDED.title,
				content_type = EXCLUDED.content_type, content = EXCLUDED.content, version = files.version + 1,
				status = 'processing', error = NULL, updated_at = now()
				WHERE $8 = '' OR files.created_by = $8
			RETURNING `+columns, me.Tenant, in.ID, in.Collection, in.Title, in.media, in.RawBody, me.Subject, me.Owner)
		if f, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[File]); errors.Is(err, pgx.ErrNoRows) {
			return notYours
		} else if err != nil {
			return err
		}
		if err := s.Enqueue(ctx, tx, "embed", me.Tenant, version{f.ID, f.Version}); err != nil {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, f.CreatedBy)
	})
	return f, err
}

func (s *Service) get(ctx context.Context, tenant, id string) (File, error) {
	rows, _ := s.DB.Query(ctx, `SELECT `+columns+` FROM knowledge.files WHERE tenant = $1 AND id = $2`, tenant, id)
	f, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[File])
	if errors.Is(err, pgx.ErrNoRows) {
		return f, server.NotFound("file")
	}
	return f, err
}

func (s *Service) list(ctx context.Context, tenant, search, collection string, p server.Page) (l server.List[File], err error) {
	const where = ` FROM knowledge.files WHERE tenant = $1 AND strpos(lower(title), lower($2)) > 0 AND ($3 = '' OR collection = $3)`
	if err = s.DB.QueryRow(ctx, `SELECT count(*)`+where, tenant, search, collection).Scan(&l.Total); err != nil {
		return l, err
	}
	rows, _ := s.DB.Query(ctx, `SELECT `+columns+where+` ORDER BY updated_at DESC, id LIMIT $4 OFFSET $5`, tenant, search, collection, p.Size, p.Offset())
	l.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[File])
	return l, err
}

var notYours = server.Fail(403, "not_yours", "only the person who uploaded the file may change it")

// remove deletes the file and its index entries. An unknown file is not an error.
func (s *Service) remove(ctx context.Context, me *server.Caller, id string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var owner string
		err := tx.QueryRow(ctx, `SELECT created_by FROM knowledge.files WHERE tenant = $1 AND id = $2 FOR UPDATE`, me.Tenant, id).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if me.Owner != "" && owner != me.Owner {
			return notYours
		}
		if _, err := tx.Exec(ctx, `DELETE FROM knowledge.files WHERE tenant = $1 AND id = $2`, me.Tenant, id); err != nil {
			return err
		}
		if err := index.Delete(ctx, tx, me.Tenant, id); err != nil {
			return err
		}
		subject := owner
		if subject == "" {
			subject = me.Subject
		}
		return s.signal(ctx, tx, me.Tenant, subject)
	})
}

// Process splits and embeds one uploaded version. Search sees either the old
// version or the new one.
func (s *Service) Process(ctx context.Context, t module.Task) (module.Save, error) {
	var v version
	if err := json.Unmarshal(t.Data, &v); err != nil {
		return nil, err
	}
	doc := index.Document{Tenant: t.Tenant, ID: v.ID}
	var media string
	var content []byte
	err := s.DB.QueryRow(ctx, `SELECT collection, title, content_type, content FROM knowledge.files WHERE tenant = $1 AND id = $2 AND version = $3`, t.Tenant, v.ID, v.Version).
		Scan(&doc.Collection, &doc.Title, &media, &content)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // deleted or replaced
	}
	if err != nil {
		return nil, err
	}
	text, markdown, err := convert(ctx, media, doc.Title, content)
	if err != nil {
		var failed *convertError
		if !errors.As(err, &failed) {
			return nil, err
		}
		return func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE knowledge.files SET status = 'failed', error = $4, updated_at = now() WHERE tenant = $1 AND id = $2 AND version = $3`, t.Tenant, v.ID, v.Version, failed.code)
			return err
		}, nil
	}
	var texts []string
	if markdown {
		texts = split(text)
	} else {
		texts = splitPlain(text)
	}
	chunks := make([]index.Chunk, len(texts))
	if len(texts) > 0 {
		vectors, err := s.Embed.Embed(ctx, texts)
		if err != nil {
			return nil, err
		}
		for i, text := range texts {
			chunks[i] = index.Chunk{Text: text, Vector: vectors[i]}
		}
	}
	return func(ctx context.Context, tx pgx.Tx) error {
		// The version under the row lock stops old work from replacing a newer upload.
		tag, err := tx.Exec(ctx, `UPDATE knowledge.files SET status = 'ready', error = NULL, updated_at = now() WHERE tenant = $1 AND id = $2 AND version = $3`, t.Tenant, v.ID, v.Version)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return index.Publish(ctx, tx, doc, chunks)
	}, nil
}

func (s *Service) GaveUp(ctx context.Context, tx pgx.Tx, t module.Task, cause error) error {
	var v version
	if err := json.Unmarshal(t.Data, &v); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE knowledge.files SET status = 'failed', error = left($4, 500), updated_at = now() WHERE tenant = $1 AND id = $2 AND version = $3`, t.Tenant, v.ID, v.Version, cause.Error())
	return err
}
