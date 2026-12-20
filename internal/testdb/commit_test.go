package testdb

import (
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestCommitParity(t *testing.T) {
	testcases.RunEngines(t, func(t *testing.T) {
		db := Postgres(t)
		worker := LostPostgresCommit(t, db)
		ctx := t.Context()
		if _, err := db.Exec(ctx, "CREATE TABLE receipts(id INTEGER PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
		next := func(id int) error {
			tx, err := worker.Begin(ctx)
			if err != nil {
				return err
			}
			defer RollbackContext(ctx, t, tx)
			if _, err = tx.Exec(ctx, "INSERT INTO receipts VALUES ($1)", id); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		checkCommitRetry(t, next, func(n *int) error { return db.QueryRow(ctx, "SELECT count(*) FROM receipts").Scan(n) })
	}, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "receipts ?#.sqlite")
		db, err := sqlitefile.Open(path, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if closeErr := db.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		})
		worker := LostSQLiteCommit(t, db, path)
		ctx := t.Context()
		if _, err = db.ExecContext(ctx, "CREATE TABLE receipts(id INTEGER PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
		next := func(id int) error {
			tx, beginErr := worker.BeginTx(ctx, nil)
			if beginErr != nil {
				return beginErr
			}
			if _, execErr := tx.ExecContext(ctx, "INSERT INTO receipts VALUES (?)", id); execErr != nil {
				if rollbackErr := tx.Rollback(); rollbackErr != nil {
					t.Error(rollbackErr)
				}
				return execErr
			}
			return tx.Commit()
		}
		checkCommitRetry(t, next, func(n *int) error { return db.QueryRowContext(ctx, "SELECT count(*) FROM receipts").Scan(n) })
	})
}

func checkCommitRetry(t *testing.T, write func(int) error, count func(*int) error) {
	t.Helper()
	for id := 1; id <= 2; id++ {
		if err := write(id); (err != nil) != (id == 1) {
			t.Fatalf("commit %d: %v", id, err)
		}
		var n int
		if err := count(&n); err != nil || n != id {
			t.Fatalf("commit %d left %d receipts: %v", id, n, err)
		}
	}
}
