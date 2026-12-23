package pg_test

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/sqlitetest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

// Four writes in preorder. Scope 1 contains 2, then its sibling 3 runs.
// The model uses ancestry, independent of how a driver stacks savepoints.
// A write rolls back at the nearest rejecting ancestor (including itself).
// Released writes survive until the root resolves.
var parents = [...]int{-1, 0, 1, 0}

func expectedHistory(reject int) (int, []int) {
	var at [4][]int
	var durable int
	for i := range parents {
		owner := i
		for owner > 0 && reject&(1<<owner) == 0 {
			owner = parents[owner]
		}
		event := i + 1
		if reject&(1<<owner) != 0 {
			event = -event
		} else {
			durable |= 1 << i
		}
		at[owner] = append(at[owner], event)
	}
	return durable, slices.Concat(at[2], at[1], at[3], at[0])
}

var errAbortScope = errors.New("abort scope")

// Each bit selects the outcome of one scope. No SQL driver or hook is mocked.
func checkHistories[T any](t *testing.T, root T, begin func(T, func(T) error) error, exec func(T, string) error, hooks func(T) record.TransactionCallbacks, read func() (int, error), poison bool) {
	runCase := testcases.Expect(t, 1<<4)
	t.Helper()
	for reject := 0; reject < 1<<len(parents); reject++ {
		runCase(fmt.Sprintf("%04b", reject), func(t *testing.T) {
			if err := exec(root, "DELETE FROM history"); err != nil {
				t.Fatal(err)
			}
			var events []int
			var visit func(T, int)
			visit = func(parent T, i int) {
				rejected := reject&(1<<i) != 0
				err := begin(parent, func(tx T) error {
					if err := exec(tx, fmt.Sprintf("INSERT INTO history VALUES (%d)", 1<<i)); err != nil {
						t.Fatal(i, err)
					}
					h := hooks(tx)
					if err := h.AfterCommit(func() { events = append(events, i+1) }); err != nil {
						t.Fatal(err)
					}
					if err := h.AfterRollback(func() { events = append(events, -i-1) }); err != nil {
						t.Fatal(err)
					}
					for j, p := range parents {
						if p == i {
							visit(tx, j)
						}
					}
					if !rejected {
						return nil
					}
					if !poison {
						return errAbortScope
					}
					// PostgreSQL aborts the scope even if application code ignores the error.
					if err := exec(tx, "SELECT 1/0"); err == nil {
						t.Fatal("fault injection failed")
					}
					return nil
				})
				if (err != nil) != rejected || rejected && !poison && !errors.Is(err, errAbortScope) {
					t.Fatalf("scope %d: %v", i, err)
				}
			}
			visit(root, 0)
			want, order := expectedHistory(reject)
			got, err := read()
			if err != nil || got != want || !slices.Equal(events, order) {
				t.Fatalf("rows %04b, events %v, err %v; want %04b, %v", got, events, err, want, order)
			}
		})
	}
}

const createHistory = "CREATE TABLE history (id integer PRIMARY KEY)"
const readHistory = "SELECT coalesce(sum(id),0) FROM history"

func TestPostgresHistories(t *testing.T) {
	runCase := testcases.Expect(t, 2)
	ctx := t.Context()
	db := testdb.Postgres(t)
	if _, err := db.Exec(ctx, createHistory); err != nil {
		t.Fatal(err)
	}
	begin := func(tx pgx.Tx, run func(pgx.Tx) error) error {
		if tx == nil {
			return nativeTransactionFunc(ctx, db, run)
		}
		return nativeTransactionFunc(ctx, tx, run)
	}
	exec := func(tx pgx.Tx, s string) error {
		var c pgdb.DB = db
		if tx != nil {
			c = tx
		}
		_, err := c.Exec(ctx, s)
		return err
	}
	read := func() (int, error) { var n int; err := db.QueryRow(ctx, readHistory).Scan(&n); return n, err }
	for _, fault := range []bool{false, true} {
		runCase(fmt.Sprintf("statement_error=%t", fault), func(t *testing.T) {
			checkHistories(t, nil, begin, exec, func(tx pgx.Tx) record.TransactionCallbacks { return pgdb.Wrap(tx).Callbacks() }, read, fault)
		})
	}
}

func TestSQLiteHistories(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, createHistory); err != nil {
		t.Fatal(err)
	}
	begin := func(tx *sqlite.Tx, run func(*sqlite.Tx) error) error {
		work := func(child *sqlite.Tx) (int, error) { return 0, run(child) }
		if tx == nil {
			_, err := sqlitetest.Transaction(ctx, db, work)
			return err
		}
		_, err := sqlitetest.Transaction(ctx, tx, work)
		return err
	}
	pool := sqlite.Wrap(db)
	exec := func(tx *sqlite.Tx, s string) error {
		c := pool
		if tx != nil {
			c = tx
		}
		_, err := c.Exec(ctx, s)
		return err
	}
	read := func() (int, error) { var n int; err := db.QueryRowContext(ctx, readHistory).Scan(&n); return n, err }
	checkHistories(t, nil, begin, exec, (*sqlite.Tx).Callbacks, read, false)
}
