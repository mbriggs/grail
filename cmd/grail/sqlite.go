package main

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

func (c cli) prepareSQLite(ctx context.Context, r migrate.Runner, snapshot string) error {
	db, err := sqlitefile.Open(r.SQLitePath, false)
	if err != nil {
		return err
	}
	var fresh bool
	err = db.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE name='schema_migrations')").Scan(&fresh)
	closeResource(db, &err)
	if err != nil {
		return err
	}
	if fresh {
		if loadSchemaIfPresentErr := loadSchemaIfPresent(ctx, r, snapshot); loadSchemaIfPresentErr != nil {
			return loadSchemaIfPresentErr
		}
	}
	if migrateErr := r.Migrate(ctx); migrateErr != nil {
		return migrateErr
	}
	if !fresh {
		return nil
	}
	if initializeErr := r.Initialize(ctx); initializeErr != nil {
		return initializeErr
	}
	exists, err := fileExists(c.path("db/seeds.sql"))
	if err != nil || !exists {
		return err
	}
	return c.seed(ctx, r)
}

func (o dbOptions) backupSQLite(ctx context.Context, args []string) (result error) {
	if o.sqliteFile == "" || len(args) != 1 || args[0] == "" {
		return errors.New("usage: grail db:backup [--sqlite FILE] NEW_FILE (requires SQLite)")
	}
	db, err := sqlitefile.OpenExisting(o.path(o.sqliteFile), true)
	if err != nil {
		return err
	}
	defer closeResource(db, &result)
	return sqlite.Backup(ctx, sqlite.Wrap(db), o.path(args[0]))
}
