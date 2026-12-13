package main

import (
	"context"
	"os"

	"grail/internal/sqlitefile"
	"grail/migrate"
)

func prepareSQLite(ctx context.Context, r migrate.Runner, snapshot string) error {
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
		if _, err := os.Stat(snapshot); err == nil {
			if err := r.Load(ctx, snapshot); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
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
	if _, err := os.Stat("db/seeds.sql"); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return seedSQLite(ctx, r)
}

func seedSQLite(ctx context.Context, r migrate.Runner) error {
	data, err := os.ReadFile("db/seeds.sql")
	if err != nil {
		return err
	}
	return r.SeedSQLite(ctx, string(data))
}
