package db

import (
	"context"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// migrationLock is the key of the lock that WithMigrationLock holds. Any number
// does, as long as nothing else on the database uses it.
const migrationLock = 0x6c696e6b74686563 // "linkthec"

// WithMigrationLock runs fn while no other process on the same database is
// inside WithMigrationLock, so nodes that start together do not migrate it
// together. The lock belongs to a transaction and goes away with it, also when
// the process dies.
func WithMigrationLock(ctx context.Context, pool *pgxpool.Pool, fn func() error) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(migrationLock)); err != nil {
			return fmt.Errorf("lock migrations: %w", err)
		}

		return fn()
	})
}

func Migrate(ctx context.Context, pool *pgxpool.Pool, migrations fs.FS, dir string) error {
	goose.SetBaseFS(migrations)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set dialect: %w", err)
	}

	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()

	if err := goose.UpContext(ctx, sqlDB, dir); err != nil {
		return fmt.Errorf("goose up: %w", err)
	}

	return nil
}
