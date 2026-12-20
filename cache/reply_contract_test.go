//go:build !grail_sqlite

package cache_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	appdb "github.com/mbriggs/grail/testdb"
	modernc "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestSQLiteBatchCleanup(t *testing.T) {
	db := appdb.SQLite(t, cache.SQLiteMigrations())
	healthy := cache.SQLite{DB: db}
	ctx := t.Context()
	check(t, healthy.Set(ctx, "one", []byte("original"), 0))
	lost := errors.New("lost statement close")
	var rollback error
	conn := sql.OpenDB(testdb.SQLiteReplies{
		Base: db.Driver(),
		DSN:  appdb.SQLitePath(t, db),
		StatementClose: func(err error) error {
			if err != nil {
				return err
			}
			return lost
		},
		Rollback: func(err error) error {
			if err != nil {
				return err
			}
			return rollback
		},
	})
	defer testcases.Close(t, conn)
	store := cache.SQLite{DB: conn}
	values := map[string][]byte{"one": []byte("replacement"), "two": []byte("new")}
	if err := store.SetMulti(ctx, values, 0); !errtree.Exact(err, lost) {
		t.Fatalf("statement cleanup was lost: %v", err)
	}
	if got, err := store.GetMulti(ctx, "one", "two"); got != nil || !errtree.Exact(err, lost) {
		t.Fatalf("read returned partial data: %v, %v", got, err)
	}
	rollback = io.ErrUnexpectedEOF
	err := store.SetMulti(ctx, values, 0)
	failure, ok := errors.AsType[*errtree.RollbackError](err)
	if !ok || !errors.Is(err, rollback) || errors.Is(err, lost) || !errors.Is(failure.OpErr, lost) {
		t.Fatalf("batch rollback was hidden: %v", err)
	}
	got, err := healthy.GetMulti(ctx, "one", "two")
	if err != nil || len(got) != 1 || string(got["one"]) != "original" {
		t.Fatalf("batch committed before statement cleanup: %v, %v", got, err)
	}
	check(t, healthy.SetMulti(ctx, values, 0))
}

// A failed acknowledgement does not mean that the insert failed. A
// conditional retry from another request must preserve the original value.
func TestConditionalWriteReply(t *testing.T) {
	t.Run("Postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cache.Migrations())
		cfg := db.Config().ConnConfig
		cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
		drop := testdb.DropNextReply(cfg)
		conn, err := pgx.ConnectConfig(t.Context(), cfg)
		check(t, err)
		defer func() { _ = conn.Close(t.Context()) }()
		drop.Store(true)
		checkConditionalWrite(t, cache.Postgres{DB: conn}.Local(), cache.Postgres{DB: db}.Local())
		if drop.Load() || !conn.IsClosed() {
			t.Fatal("missing connection loss")
		}
	})
	t.Run("SQLite", func(t *testing.T) {
		db := appdb.SQLite(t, cache.SQLiteMigrations())
		path := appdb.SQLitePath(t, db)
		lost := false
		fault := sql.OpenDB(testdb.SQLiteReplies{Base: db.Driver(), DSN: path, Commit: func(err error) error {
			if err != nil {
				return err
			}
			lost = true
			return io.ErrUnexpectedEOF
		}})
		defer func() { check(t, fault.Close()) }()
		checkConditionalWrite(t, cache.SQLite{DB: fault}.Local(), cache.SQLite{DB: db}.Local())
		if !lost {
			t.Fatal("missing commit")
		}
		tx, err := db.BeginTx(t.Context(), nil)
		check(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(t.Context(), "UPDATE grail_cache_entries SET value=value")
		check(t, err)
		_, err = (cache.SQLite{DB: fault}).SetIfAbsent(t.Context(), "other", nil, 0)
		var busy *modernc.Error
		if !errors.As(err, &busy) || busy.Code() != sqlite3.SQLITE_BUSY {
			t.Fatalf("expected busy writer, got %v", err)
		}
		check(t, tx.Rollback())
		inserted, err := (cache.SQLite{DB: db}).SetIfAbsent(t.Context(), "other", nil, 0)
		if err != nil || !inserted {
			t.Fatal(inserted, err)
		}
	})
}

func checkConditionalWrite(t *testing.T, uncertain, healthy cache.Local) {
	t.Helper()
	ctx := t.Context()
	if inserted, err := uncertain.SetIfAbsent(ctx, "key", []byte("first"), 0); err == nil || inserted {
		t.Fatal(inserted, err)
	}
	if inserted, err := healthy.SetIfAbsent(ctx, "key", []byte("second"), 0); err != nil || inserted {
		t.Fatal(inserted, err)
	}
	got, found, err := healthy.Get(ctx, "key")
	if err != nil || !found || string(got) != "first" {
		t.Fatal(string(got), found, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if inserted, err := healthy.SetIfAbsent(canceled, "canceled", nil, 0); !errors.Is(err, context.Canceled) || inserted {
		t.Fatal(inserted, err)
	}
	if _, found, err := healthy.Get(ctx, "canceled"); err != nil || found {
		t.Fatal(found, err)
	}
}
