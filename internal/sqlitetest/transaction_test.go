package sqlitetest_test

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/sqlitetest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func TestTransaction(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, "CREATE TABLE items(id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	undo := errors.New("undo")
	n, err := sqlitetest.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		if _, insertErr := tx.ExecContext(ctx, "INSERT INTO items VALUES(1)"); insertErr != nil {
			return 0, insertErr
		}
		// A nested call must open a savepoint, leaving the outer row alone.
		if undone := sqlitetest.TransactionFunc(ctx, tx, func(inner *sqlite.Tx) error {
			_, insertErr := inner.ExecContext(ctx, "INSERT INTO items VALUES(2)")
			return errors.Join(insertErr, undo)
		}); !errors.Is(undone, undo) {
			return 0, undone
		}
		var count int
		scanErr := tx.QueryRowContext(ctx, "SELECT count(*) FROM items").Scan(&count)
		return count, scanErr
	})
	if err != nil {
		t.Fatal(n, err)
	}
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM items").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
