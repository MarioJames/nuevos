package files

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/server"
)

type Collection struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Files       int       `json:"files" doc:"number of files in the knowledge base"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at" doc:"latest file change, or the creation time when there are no files"`
}

type collectionBody struct {
	Name        string `json:"name" minLength:"1" maxLength:"50"`
	Description string `json:"description" maxLength:"200"`
}

type putCollection struct {
	ID   string `path:"id" minLength:"1" maxLength:"200"`
	Body collectionBody
}

// signal tells the open pages of a person that their knowledge changed.
func (s *Service) signal(ctx context.Context, tx pgx.Tx, tenant, subject string) error {
	if s.Signal == nil {
		return nil
	}
	return s.Signal(ctx, tx, tenant, subject)
}

const collectionSelect = `SELECT c.id, c.name, c.description, count(f.id), c.created_by, c.created_at,
	COALESCE(max(f.updated_at), c.created_at)
	FROM knowledge.collections c
	LEFT JOIN knowledge.files f ON f.tenant = c.tenant AND f.collection = c.id`

func (s *Service) listCollections(ctx context.Context, tenant string) ([]Collection, error) {
	rows, _ := s.DB.Query(ctx, collectionSelect+` WHERE c.tenant = $1 GROUP BY c.id, c.name, c.description, c.created_by, c.created_at ORDER BY c.name, c.id`, tenant)
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Collection])
	if items == nil {
		items = []Collection{}
	}
	return items, err
}

func (s *Service) putCollection(ctx context.Context, me *server.Caller, in *putCollection) (c Collection, err error) {
	name := strings.TrimSpace(in.Body.Name)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 50 {
		return c, server.Invalid("name must have 1 to 50 characters")
	}
	description := strings.TrimSpace(in.Body.Description)
	if utf8.RuneCountInString(description) > 200 {
		return c, server.Invalid("description must have at most 200 characters")
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var creator string
		err := tx.QueryRow(ctx, `SELECT created_by FROM knowledge.collections WHERE tenant = $1 AND id = $2 FOR UPDATE`, me.Tenant, in.ID).Scan(&creator)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if _, err := tx.Exec(ctx, `INSERT INTO knowledge.collections (tenant, id, name, description, created_by) VALUES ($1, $2, $3, $4, $5)`,
				me.Tenant, in.ID, name, description, me.Subject); err != nil {
				return err
			}
		case err != nil:
			return err
		case me.Owner != "" && creator != me.Owner:
			return server.NotFound("collection")
		default:
			if _, err := tx.Exec(ctx, `UPDATE knowledge.collections SET name = $3, description = $4 WHERE tenant = $1 AND id = $2`,
				me.Tenant, in.ID, name, description); err != nil {
				return err
			}
		}
		row := tx.QueryRow(ctx, collectionSelect+` WHERE c.tenant = $1 AND c.id = $2 GROUP BY c.id, c.name, c.description, c.created_by, c.created_at`, me.Tenant, in.ID)
		if err := row.Scan(&c.ID, &c.Name, &c.Description, &c.Files, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, c.CreatedBy)
	})
	return c, err
}

func (s *Service) removeCollection(ctx context.Context, me *server.Caller, id string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var creator string
		err := tx.QueryRow(ctx, `SELECT created_by FROM knowledge.collections WHERE tenant = $1 AND id = $2 FOR UPDATE`, me.Tenant, id).Scan(&creator)
		if errors.Is(err, pgx.ErrNoRows) {
			return server.NotFound("collection")
		}
		if err != nil {
			return err
		}
		if me.Owner != "" && creator != me.Owner {
			return server.NotFound("collection")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM knowledge.files WHERE tenant = $1 AND collection = $2`, me.Tenant, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM knowledge.documents WHERE tenant = $1 AND collection = $2`, me.Tenant, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM knowledge.collections WHERE tenant = $1 AND id = $2`, me.Tenant, id); err != nil {
			return err
		}
		subject := creator
		if subject == "" {
			subject = me.Subject
		}
		return s.signal(ctx, tx, me.Tenant, subject)
	})
}

func (s *Service) collectionRoutes(api *server.Group) {
	server.Handle(api, "GET /collections", "read", func(ctx context.Context, me *server.Caller, _ *struct{}) ([]Collection, error) {
		return s.listCollections(ctx, me.Tenant)
	})
	server.Handle(api, "PUT /collections/{id}", "write", func(ctx context.Context, me *server.Caller, in *putCollection) (Collection, error) {
		return s.putCollection(ctx, me, in)
	}, server.Owned)
	server.Handle(api, "DELETE /collections/{id}", "write", func(ctx context.Context, me *server.Caller, in *one) (server.None, error) {
		return server.None{}, s.removeCollection(ctx, me, in.ID)
	}, server.Owned)
}
