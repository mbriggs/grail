package pg_test

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/sqlitetest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func commitDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { testcases.Close(t, db) })
	return db
}

func TestAllTransactionsCommit(t *testing.T) {
	ctx := t.Context()
	db := commitDB(t)
	n := 0
	count := func() { n++ }
	if err := record.AfterAllTransactionsCommit(count); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	pool := sqlite.Wrap(db).Callbacks()
	if err := record.AfterAllTransactionsCommit(count, pool); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if err := record.AfterAllTransactionsCommit(count, pool, record.TransactionCallbacks{}); !errors.Is(err, record.ErrUnmanagedTransaction) || n != 2 {
		t.Fatal(n, err)
	}
	abort := errors.New("abort")
	for _, rollback := range []bool{true, false} {
		var closed record.TransactionCallbacks
		_, err := sqlitetest.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
			outer := tx.Callbacks()
			_, err := sqlitetest.Transaction(ctx, tx, func(child *sqlite.Tx) (int, error) {
				closed = child.Callbacks()
				if err := record.AfterAllTransactionsCommit(count, outer, closed, outer); err != nil {
					return 0, err
				}
				if rollback {
					return 0, abort
				}
				return 1, nil
			})
			if rollback && !errors.Is(err, abort) || !rollback && err != nil {
				t.Fatal(err)
			}
			if n != 2 {
				t.Fatal("ran on release", n)
			}
			if err := record.AfterAllTransactionsCommit(count, outer, closed); !errors.Is(err, sql.ErrTxDone) {
				t.Fatal(err)
			}
			return 1, nil
		})
		if err != nil || rollback && n != 2 || !rollback && n != 3 {
			t.Fatal(n, err)
		}
	}
}

func TestAllConcurrentCommits(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const size = 5
	scopes := make(chan record.TransactionCallbacks, size)
	finish := make(chan struct{})
	results := make(chan error, size)
	for range size {
		db := commitDB(t)
		go func() {
			_, err := sqlitetest.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
				scopes <- tx.Callbacks()
				select {
				case <-finish:
					return 1, nil
				case <-ctx.Done():
					return 0, ctx.Err()
				}
			})
			results <- err
		}()
	}
	var all []record.TransactionCallbacks
	for range size {
		select {
		case scope := <-scopes:
			all = append(all, scope)
		case err := <-results:
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	err := record.AfterAllTransactionsCommit(func() { calls.Add(1) }, all...)
	close(finish)
	if err != nil {
		t.Fatal(err)
	}
	for range size {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

func TestAllMixedTransactions(t *testing.T) {
	ctx := t.Context()
	pg := testdb.Postgres(t)
	local := commitDB(t)
	abort := errors.New("abort")
	for _, fail := range []string{"postgres", "sqlite", "neither"} {
		t.Run(fail, func(t *testing.T) {
			called := 0
			err := nativeTransactionFunc(ctx, pg, func(tx pgx.Tx) error {
				_, err := sqlitetest.Transaction(ctx, local, func(child *sqlite.Tx) (int, error) {
					err := record.AfterAllTransactionsCommit(func() { called++ }, pgdb.Wrap(pg).Callbacks(), pgdb.Wrap(tx).Callbacks(), child.Callbacks())
					if err != nil {
						return 0, err
					}
					if fail == "sqlite" {
						return 0, abort
					}
					return 1, nil
				})
				if called != 0 {
					t.Fatal("ran before outer commit")
				}
				if fail == "sqlite" && errors.Is(err, abort) {
					return nil
				}
				if fail == "postgres" {
					return abort
				}
				return err
			})
			if fail == "postgres" && !errors.Is(err, abort) || fail != "postgres" && err != nil {
				t.Fatal(err)
			}
			if fail == "neither" && called != 1 || fail != "neither" && called != 0 {
				t.Fatal(called)
			}
		})
	}
}
