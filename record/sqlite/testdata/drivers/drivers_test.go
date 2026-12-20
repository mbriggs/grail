package drivers_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
	_ "github.com/ncruces/go-sqlite3/driver"
	_ "modernc.org/sqlite"
)

func TestDrivers(t *testing.T) {
	for _, driver := range []string{"sqlite", "sqlite3"} {
		t.Run(driver, func(t *testing.T) {
			db, err := sql.Open(driver, filepath.Join(t.TempDir(), "test.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(2)
			ctx := t.Context()
			var journal string
			if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journal); err != nil || journal != "wal" {
				t.Fatal(journal, err)
			}
			if _, err := db.ExecContext(ctx, "CREATE TABLE entries(id INTEGER PRIMARY KEY)"); err != nil {
				t.Fatal(err)
			}
			type entry struct{ ID int64 }
			entries := sqlite.From("", "entries", []string{"id"}, func(e *entry) []any { return []any{&e.ID} })
			rollback := errors.New("discard inner insert")
			err = sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
				if _, err := tx.ExecContext(ctx, "INSERT INTO entries VALUES (1)"); err != nil {
					return err
				}
				innerErr := sqlite.TransactionFunc(ctx, tx, func(inner *sqlite.Tx) error {
					if _, err := inner.ExecContext(ctx, "INSERT INTO entries VALUES (2)"); err != nil {
						return err
					}
					return rollback
				})
				if !errors.Is(innerErr, rollback) {
					return errors.New("savepoint did not propagate rollback")
				}
				// A second reader should see the last committed snapshot.
				rows, err := entries.All(ctx, db)
				if err != nil {
					return err
				}
				if len(rows) != 0 {
					return errors.New("reader observed uncommitted rows")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			rows, err := entries.All(ctx, db)
			if err != nil || len(rows) != 1 || rows[0].ID != 1 {
				t.Fatal(rows, err)
			}
		})
	}
}
