//go:build !grail_sqlite

package migrate_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
)

func TestMigrationParity(t *testing.T) {
	t.Run("Postgres", func(t *testing.T) {
		url, conn := database(t)
		lock := func(acquire bool) {
			stmt := "SELECT pg_advisory_unlock_all()"
			if acquire {
				stmt = "SELECT pg_advisory_lock(715230441995)"
			}
			_, err := conn.Exec(t.Context(), stmt)
			must(t, err)
		}
		migrationParity(t, migrate.Runner{URL: url, Environment: "test"}, lock, func(dst ...any) error {
			return conn.QueryRow(t.Context(), restartState).Scan(dst...)
		})
	})
	t.Run("SQLite", func(t *testing.T) {
		r := sqliteRunner(t, nil)
		db, err := sqlitefile.Open(r.SQLitePath, false)
		must(t, err)
		defer testcases.Close(t, db)
		conn, err := db.Conn(t.Context())
		must(t, err)
		defer testcases.Close(t, conn)
		lock := func(acquire bool) {
			stmt := "ROLLBACK"
			if acquire {
				stmt = "BEGIN IMMEDIATE"
			}
			_, execErr := conn.ExecContext(t.Context(), stmt)
			must(t, execErr)
		}
		migrationParity(t, r, lock, func(dst ...any) error {
			return conn.QueryRowContext(t.Context(), restartState).Scan(dst...)
		})
	})
}

func migrationParity(t *testing.T, r migrate.Runner, lock func(bool), read func(...any) error) {
	t.Helper()
	ctx := t.Context()
	r.Progress = io.Discard
	r.Sources = restartSources("")
	must(t, r.To(ctx, 1))
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := r.Migrate(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled migration: %v", err)
	}
	lock(true)
	if err := r.Migrate(ctx); !errors.Is(err, migrate.ErrLocked) {
		t.Fatalf("contended migration: %v", err)
	}
	lock(false)
	// Fail after inserting row 2 by violating the existing primary key.
	r.Sources = restartSources("INSERT INTO carried VALUES (1);")
	if err := r.Migrate(ctx); err == nil {
		t.Fatal("accepted duplicate primary key")
	}
	if err := r.Check(ctx); !errors.Is(err, migrate.ErrPending) {
		t.Fatalf("after failed migration: %v", err)
	}
	verifyMigrationRestart(t, r, "inside", read)
}
