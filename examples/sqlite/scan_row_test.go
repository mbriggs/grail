package sqlite

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
)

func TestScanCatalogRow(t *testing.T) {
	ctx, db := catalog(t)
	db.DB.SetMaxOpenConns(1)
	read := func(q sqlite.DB) (string, error) {
		var name string
		err := sqlite.ScanRow(ctx, q, "SELECT name FROM products WHERE id=?", []any{1}, &name)
		return name, err
	}
	original, err := read(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	var closed *sqlite.Tx
	err = sqlite.TransactionFunc(ctx, db.DB, func(tx *sqlite.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE products SET name='Temporary' WHERE id=1"); err != nil {
			return err
		}
		name, err := sqlite.Transaction(ctx, tx, func(sp *sqlite.Tx) (string, error) {
			closed = sp
			return read(sp)
		})
		if err != nil {
			return err
		}
		if name != "Temporary" || name == original {
			return errors.New("savepoint missed uncommitted update")
		}
		if _, err := read(closed); !errors.Is(err, sql.ErrTxDone) {
			return errors.New("released savepoint fell through to parent")
		}
		_, err = read(tx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var name string
	if err := sqlite.ScanRow(ctx, db.DB, "SELECT name FROM products WHERE 0", nil, &name); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	var raw sql.RawBytes
	if err := sqlite.ScanRow(ctx, db.DB, "SELECT 1", nil, &raw); err == nil {
		t.Fatal("borrowed buffer escaped")
	}
}
