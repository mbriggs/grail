package sqlite_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestOpenRecordPool(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.sqlite3")
	must(t, os.WriteFile(path, nil, 0600))
	pool, err := sqlite.Open(path)
	must(t, err)
	defer testcases.Close(t, pool)
	ctx := t.Context()
	var released record.Tx
	must(t, pool.Transaction(ctx, func(tx record.Tx) error {
		native, err := sqlite.Unwrap(tx)
		if err != nil {
			return err
		}
		return tx.Transaction(ctx, func(inner record.Tx) error {
			released = inner
			savepoint, err := sqlite.Unwrap(inner)
			if err != nil {
				return err
			}
			if savepoint != native {
				t.Error("savepoint changed connection")
			}
			rows, err := inner.Query(ctx, "SELECT x'CAFEBABE'")
			if err != nil {
				return err
			}
			defer testcases.Close(t, rows)
			var raw sql.RawBytes
			if !rows.Next() || rows.Scan(&raw) == nil {
				t.Error("expected a row that rejects borrowed bytes", rows.Err())
			}
			return rows.Err()
		})
	}))
	if _, err := sqlite.Unwrap(released); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("unwrapped released savepoint: %v", err)
	}
}
