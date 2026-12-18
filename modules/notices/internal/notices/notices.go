// Package notices keeps the notices of a person: things that wait for them,
// or that are finished.
package notices

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// Item is a notice as callers see it.
type Item struct {
	Key       string     `json:"key"`
	Kind      string     `json:"kind"`
	Title     string     `json:"title"`
	Href      string     `json:"href"`
	CreatedAt time.Time  `json:"created_at"`
	ReadAt    *time.Time `json:"read_at"`
}

// Items is the newest notices of a person and how many of them are unread.
type Items struct {
	Items  []Item `json:"items"`
	Unread int    `json:"unread"`
}

type Service struct {
	DB     *pgxpool.Pool
	Signal func(ctx context.Context, tx pgx.Tx, tenant, subject string) error
}

// signal tells the open pages of a person that their notices changed. It does
// nothing when there is no one to tell.
func (s *Service) signal(ctx context.Context, tx pgx.Tx, tenant, subject string) error {
	if s.Signal == nil {
		return nil
	}
	return s.Signal(ctx, tx, tenant, subject)
}

// Notify stores a notice. A new notice for the same key replaces the old one
// and is unread again.
func (s *Service) Notify(ctx context.Context, tx pgx.Tx, tenant string, n module.Notice) error {
	if tenant == "" || n.Key == "" {
		return server.Invalid("a notice needs a tenant and a key")
	}
	if !slices.Contains([]string{"waiting", "done", "failed"}, n.Kind) {
		return server.Invalid("notice kind is not valid")
	}
	if !strings.HasPrefix(n.Href, "/") || strings.HasPrefix(n.Href, "//") {
		return server.Invalid("notice href must start with a single /")
	}
	title := n.Title
	if runes := []rune(title); len(runes) > 200 {
		title = string(runes[:200])
	}
	if _, err := tx.Exec(ctx, `INSERT INTO notices.notices (tenant, subject, key, kind, title, href)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (tenant, subject, key) DO UPDATE SET kind = EXCLUDED.kind, title = EXCLUDED.title,
			href = EXCLUDED.href, created_at = now(), read_at = NULL`,
		tenant, n.Subject, n.Key, n.Kind, title, n.Href); err != nil {
		return err
	}
	return s.signal(ctx, tx, tenant, n.Subject)
}

// Settle removes a notice that nobody needs any more.
func (s *Service) Settle(ctx context.Context, tx pgx.Tx, tenant, subject, key string) error {
	tag, err := tx.Exec(ctx, `DELETE FROM notices.notices WHERE tenant = $1 AND subject = $2 AND key = $3`, tenant, subject, key)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	return s.signal(ctx, tx, tenant, subject)
}

// Cleanup removes notices older than 30 days.
func (s *Service) Cleanup(_ context.Context, _ module.Task) (module.Save, error) {
	return func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM notices.notices WHERE created_at < now() - interval '30 days'`)
		return err
	}, nil
}

const ownedBy = `($2 = '' OR subject = $2)`

func (s *Service) list(ctx context.Context, tenant, subject string) (Items, error) {
	var out Items
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM notices.notices
		WHERE tenant = $1 AND `+ownedBy+` AND read_at IS NULL`, tenant, subject).Scan(&out.Unread); err != nil {
		return out, err
	}
	rows, _ := s.DB.Query(ctx, `SELECT key, kind, title, href, created_at, read_at FROM notices.notices
		WHERE tenant = $1 AND `+ownedBy+` ORDER BY created_at DESC, key DESC LIMIT 50`, tenant, subject)
	var err error
	out.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Item])
	if out.Items == nil {
		out.Items = []Item{}
	}
	return out, err
}

// read marks notices as read: the keys given, or all of them when keys is nil.
func (s *Service) read(ctx context.Context, me *server.Caller, keys []string) error {
	if keys != nil {
		for _, k := range keys {
			if k == "" {
				return server.Invalid("keys must not contain an empty key")
			}
		}
		if len(keys) == 0 {
			return nil
		}
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		if keys == nil {
			_, err = tx.Exec(ctx, `UPDATE notices.notices SET read_at = now()
				WHERE tenant = $1 AND `+ownedBy+` AND read_at IS NULL`, me.Tenant, me.Subject)
		} else {
			_, err = tx.Exec(ctx, `UPDATE notices.notices SET read_at = now()
				WHERE tenant = $1 AND `+ownedBy+` AND key = ANY($3)`, me.Tenant, me.Subject, keys)
		}
		if err != nil {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, me.Subject)
	})
}

func (s *Service) removeRead(ctx context.Context, me *server.Caller) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM notices.notices
			WHERE tenant = $1 AND `+ownedBy+` AND read_at IS NOT NULL`, me.Tenant, me.Subject)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, me.Subject)
	})
}
