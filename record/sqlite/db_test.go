package sqlite_test

import (
	"context"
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
	startup, cancel := context.WithCancel(t.Context())
	pool, err := sqlite.Open(startup, path, sqlite.BackgroundCheckpoints)
	cancel()
	must(t, err)
	defer testcases.Close(t, pool)
	ctx := t.Context()
	nativePool, err := sqlite.UnwrapPool(pool)
	must(t, err)
	var auto int
	must(t, nativePool.QueryRowContext(ctx, "PRAGMA wal_autocheckpoint").Scan(&auto))
	if auto != 0 {
		t.Fatalf("application pool has automatic checkpoints: %d", auto)
	}
	var released record.Tx
	must(t, pool.Transaction(ctx, func(tx record.Tx) error {
		if _, err := sqlite.UnwrapPool(tx); err == nil {
			t.Error("transaction escaped into pool")
		}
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
