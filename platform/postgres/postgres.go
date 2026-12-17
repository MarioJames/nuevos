// Package postgres opens pools and applies embedded migrations.
package postgres

import (
	"context"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"
)

// Open connects and applies the pending migrations found in dir of files.
// Every component records its versions in its own table, so components that
// share a database migrate independently. maxConns 0 keeps the pgx default.
func Open(ctx context.Context, url string, maxConns int32, module string, files fs.FS) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if maxConns > 0 {
		cfg.MaxConns = maxConns
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, pool, files, "migrations", "schema_version_"+module); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate %s: %w", module, err)
	}
	return pool, nil
}

// Migrate applies the pending migrations of one module through the shared pool.
func Migrate(ctx context.Context, pool *pgxpool.Pool, module string, files fs.FS) error {
	if err := migrate(ctx, pool, files, "migrations", "schema_version_"+module); err != nil {
		return fmt.Errorf("migrate %s: %w", module, err)
	}
	return nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool, files fs.FS, dir, versionTable string) error {
	sub, err := fs.Sub(files, dir)
	if err != nil {
		return err
	}
	// Instances that start together must not migrate at the same time.
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300)) // try every second
	if err != nil {
		return err
	}
	versions, err := database.NewStore(database.DialectPostgres, versionTable)
	if err != nil {
		return err
	}
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectCustom, db, sub, goose.WithStore(versions), goose.WithSessionLocker(locker))
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}
