package schema_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/schema"
	catalog "github.com/mbriggs/grail/schema/sqlite"
	_ "modernc.org/sqlite"
)

func TestInspectCancellation(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(t.Context(), "CREATE TABLE widgets(id INTEGER PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
		checkInspection(t, func(ctx context.Context) ([]schema.Table, error) { return catalog.Inspect(ctx, db) })
	})
	t.Run("Postgres", func(t *testing.T) {
		db := testdb.Postgres(t)
		if _, err := db.Exec(t.Context(), "CREATE TABLE widgets(id INTEGER PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
		checkInspection(t, func(ctx context.Context) ([]schema.Table, error) {
			//nolint:contextcheck // The pool must supply a live connection before Inspect receives the cancelled context.
			conn, err := db.Acquire(t.Context())
			if err != nil {
				return nil, err
			}
			defer conn.Release()
			return schema.Inspect(ctx, conn.Conn(), "public")
		})
	})
}

func checkInspection(t *testing.T, inspect func(context.Context) ([]schema.Table, error)) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if tables, err := inspect(ctx); !errors.Is(err, context.Canceled) || len(tables) != 0 {
		t.Fatal(tables, err)
	}
	tables, err := inspect(t.Context())
	if err != nil || len(tables) != 1 || tables[0].Name != "widgets" {
		t.Fatal(tables, err)
	}
}
