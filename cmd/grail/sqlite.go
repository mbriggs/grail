package main

import (
	"context"
	"os"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/migrate"
)

func (c cli) prepareSQLite(ctx context.Context, r migrate.Runner, snapshot string) error {
	db, err := sqlitefile.Open(r.SQLitePath, false)
	if err != nil {
		return err
	}
	var fresh bool
	err = db.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE name='schema_migrations')").Scan(&fresh)
	db.Close()
	if err != nil {
		return err
	}
	if fresh {
		if err := loadSchemaIfPresent(ctx, r, snapshot); err != nil {
			return err
		}
	}
	if err := r.Migrate(ctx); err != nil {
		return err
	}
	if !fresh {
		return nil
	}
	if err := r.Initialize(ctx); err != nil {
		return err
	}
	exists, err := fileExists(c.path("db/seeds.sql"))
	if err != nil || !exists {
		return err
	}
	return c.seedSQLite(ctx, r)
}

func (c cli) seedSQLite(ctx context.Context, r migrate.Runner) error {
	data, err := os.ReadFile(c.path("db/seeds.sql"))
	if err != nil {
		return err
	}
	return r.SeedSQLite(ctx, string(data))
}
