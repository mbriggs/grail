package record_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	sqlitejob "github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

type destruction struct {
	Target        string
	IDs           []int
	Tenant, Owner int
}

// The fixtures use the same transaction and queue adapters.
type destructionTx struct {
	exec      func(string, ...any) error
	ids       func(string, ...any) ([]int, error)
	enqueue   func(destruction) error
	forUpdate string
}

// Line IDs are never reused. There is no immediate FK to the retired order.
func (tx destructionTx) retire(owner int, soft bool) error {
	statement := "DELETE FROM orders WHERE id=$1"
	if soft {
		statement = "UPDATE orders SET retired=true WHERE id=$1"
	}
	if err := tx.exec(statement, owner); err != nil {
		return err
	}
	after := 0
	for {
		ids, err := tx.ids("SELECT id FROM lines WHERE order_id=$1 AND id>$2 ORDER BY id LIMIT 2", owner, after)
		if err != nil || len(ids) == 0 {
			return err
		}
		if err := tx.enqueue(destruction{Owner: owner, IDs: ids}); err != nil {
			return err
		}
		after = ids[len(ids)-1]
	}
}

var errLineFault = errors.New("second child rejected")

func isLineFault(err error) bool { return errors.Is(err, errLineFault) }

func (tx destructionTx) destroy(batch destruction, fail bool) (blocked bool, err error) {
	live, err := tx.ids("SELECT id FROM orders WHERE id=$1 AND NOT retired", batch.Owner)
	if err != nil || len(live) > 0 {
		return len(live) > 0, err
	}
	for _, id := range batch.IDs {
		if fail && id == 2 {
			return false, errLineFault
		}
		if err := tx.exec("DELETE FROM lines WHERE id=$1 AND order_id=$2", id, batch.Owner); err != nil {
			return false, err
		}
	}
	return false, nil
}

type destructionRun struct {
	sqlite *sql.DB
	begin  func(func(destructionTx) error) error
	poll   func(func(destructionTx, int64, destruction) error) (bool, error)
}

func TestPostgresAsyncDestroy(t *testing.T) {
	checkDestruction(t, postgresDestruction(t, testdb.Postgres(t, job.Migrations()), "order.lines"))
}

func postgresDestruction(t *testing.T, db *pgxpool.Pool, name job.Queue[destruction]) destructionRun {
	ctx := t.Context()
	runner := job.Runner[destruction]{Queue: name, Rules: []job.Rule[destruction]{
		{Name: "fault", Match: isLineFault, Wait: job.Fixed(0, 0)},
	}}
	adapt := func(tx pgx.Tx) destructionTx {
		return destructionTx{
			forUpdate: " FOR UPDATE",
			exec:      func(q string, args ...any) error { _, err := tx.Exec(ctx, q, args...); return err },
			ids: func(q string, args ...any) ([]int, error) {
				rows, err := tx.Query(ctx, q, args...)
				if err != nil {
					return nil, err
				}
				return pgx.CollectRows(rows, pgx.RowTo[int])
			},
			enqueue: func(batch destruction) error { return runner.Queue.Enqueue(ctx, tx, batch) },
		}
	}
	return destructionRun{
		begin: func(fn func(destructionTx) error) error {
			return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error { return fn(adapt(tx)) })
		},
		poll: func(fn func(destructionTx, int64, destruction) error) (bool, error) {
			return runner.WorkOneTx(ctx, db, func(_ context.Context, tx pgx.Tx, jobID int64, batch destruction) error {
				return fn(adapt(tx), jobID, batch)
			})
		},
	}
}

func TestSQLiteAsyncDestroy(t *testing.T) {
	checkDestruction(t, sqliteDestruction(t, "order.lines"))
}

func sqliteDestruction(t *testing.T, name sqlitejob.Queue[destruction]) destructionRun {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "shop.db")
	migrations := migrate.Runner{SQLitePath: path, Sources: []fs.FS{sqlitejob.Migrations()}}
	if err := migrations.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitefile.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, db) })
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
		t.Fatal(err)
	}
	runner := sqlitejob.Runner[destruction]{Queue: name, Rules: []sqlitejob.Rule[destruction]{
		{Name: "fault", Match: isLineFault, Wait: job.Fixed(0, 0)},
	}}
	adapt := func(tx *sqlite.Tx) destructionTx {
		return destructionTx{
			exec: func(q string, args ...any) error { _, err := tx.ExecContext(ctx, q, args...); return err },
			ids: func(q string, args ...any) ([]int, error) {
				rows, err := tx.QueryContext(ctx, q, args...)
				if err != nil {
					return nil, err
				}
				defer func() {
					if closeErr := rows.Close(); closeErr != nil {
						t.Error(closeErr)
					}
				}()
				var ids []int
				for rows.Next() {
					var id int
					if err := rows.Scan(&id); err != nil {
						return nil, err
					}
					ids = append(ids, id)
				}
				return ids, rows.Err()
			},
			enqueue: func(batch destruction) error { return runner.Queue.Enqueue(ctx, tx, batch) },
		}
	}
	return destructionRun{
		sqlite: db,
		begin: func(fn func(destructionTx) error) error {
			_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) { return 0, fn(adapt(tx)) })
			return err
		},
		poll: func(fn func(destructionTx, int64, destruction) error) (bool, error) {
			registered, registerErr := runner.HandleTx(func(_ context.Context, tx *sqlite.Tx, jobID int64, batch destruction) error {
				return fn(adapt(tx), jobID, batch)
			}).Poll(db)
			if registerErr != nil {
				return false, registerErr
			}
			return registered(ctx)
		},
	}
}

type destroyTrace struct {
	Batches            [][]int
	Partial, Remaining []int
	Owners             []int // negative ID denotes a retired owner
	Blocked            int
}

func expectedDestruction() map[string]destroyTrace {
	batches := [][]int{{1, 2}, {3}}
	all := []int{1, 2, 3, 4}
	live := []int{1, 2}
	deleted := []int{2}
	return map[string]destroyTrace{
		"rollback": {Batches: [][]int{}, Blocked: 0, Partial: []int{}, Remaining: all, Owners: live},
		"empty":    {Batches: [][]int{}, Blocked: 0, Partial: []int{}, Remaining: []int{4}, Owners: deleted},
		"hard":     {Batches: batches, Blocked: 0, Partial: []int{}, Remaining: []int{4}, Owners: deleted},
		"soft":     {Batches: batches, Blocked: 0, Partial: []int{}, Remaining: []int{4}, Owners: []int{-1, 2}},
		"restore":  {Batches: batches, Blocked: 2, Partial: []int{}, Remaining: all, Owners: live},
		"recreate": {Batches: batches, Blocked: 2, Partial: []int{}, Remaining: all, Owners: live},
		"move":     {Batches: batches, Blocked: 0, Partial: []int{}, Remaining: []int{2, 4}, Owners: deleted},
		"late":     {Batches: batches, Blocked: 0, Partial: []int{}, Remaining: []int{4, 5}, Owners: deleted},
		"retry":    {Batches: batches, Blocked: 0, Partial: all, Remaining: []int{4}, Owners: deleted},
	}
}

func checkDestruction(t *testing.T, r destructionRun) {
	exec := func(t *testing.T, q string) {
		t.Helper()
		if err := r.begin(func(tx destructionTx) error { return tx.exec(q) }); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, "CREATE TABLE orders(id integer PRIMARY KEY,retired boolean NOT NULL DEFAULT false); CREATE TABLE lines(id integer PRIMARY KEY,order_id integer NOT NULL)")
	run := testcases.Expect(t, 9)
	for scenario, want := range expectedDestruction() {
		run(scenario, func(t *testing.T) {
			exec(t, "DELETE FROM lines; DELETE FROM orders; INSERT INTO orders(id) VALUES(1),(2); INSERT INTO lines VALUES(1,1),(2,1),(3,1),(4,2)")
			if scenario == "empty" {
				exec(t, "DELETE FROM lines WHERE order_id=1")
			}
			err := r.begin(func(tx destructionTx) error {
				if err := tx.retire(1, scenario == "soft" || scenario == "restore"); err != nil {
					return err
				}
				if scenario == "rollback" {
					return errAbortScope
				}
				return nil
			})
			if scenario == "rollback" && !errtree.Exact(err, errAbortScope) || scenario != "rollback" && err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "restore":
				exec(t, "UPDATE orders SET retired=false WHERE id=1")
			case "recreate":
				exec(t, "INSERT INTO orders(id) VALUES(1)")
			case "late":
				exec(t, "INSERT INTO lines VALUES(5,1)")
			case "move":
				exec(t, "UPDATE lines SET order_id=2 WHERE id=2")
			}
			got := r.drain(t, scenario == "retry")
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v want %+v", got, want)
			}
		})
	}
}

func (r destructionRun) drain(t *testing.T, fail bool) destroyTrace {
	read := func(query string) []int {
		var ids []int
		if err := r.begin(func(tx destructionTx) error {
			var err error
			ids, err = tx.ids(query)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	const lines = "SELECT id FROM lines ORDER BY id"
	var failedJob int64
	trace := destroyTrace{Batches: [][]int{}, Partial: []int{}}
	for attempt := 0; attempt < 4; attempt++ {
		worked, err := r.poll(func(tx destructionTx, jobID int64, batch destruction) error {
			if batch.Owner != 1 {
				return fmt.Errorf("wrong owner %d", batch.Owner)
			}
			blocked, err := tx.destroy(batch, fail)
			if errors.Is(err, errLineFault) {
				if jobID <= 0 || !slices.Equal(batch.IDs, []int{1, 2}) {
					t.Fatalf("unexpected failed batch %d %+v", jobID, batch)
				}
				failedJob = jobID
			} else if failedJob != 0 && failedJob == jobID {
				if !slices.Equal(batch.IDs, []int{1, 2}) {
					t.Fatalf("changed retry %+v", batch)
				}
				failedJob = 0
			}
			if blocked {
				trace.Blocked++
			}
			if err == nil {
				trace.Batches = append(trace.Batches, batch.IDs)
			}
			return err
		})
		if fail && worked && errors.Is(err, errLineFault) {
			trace.Partial = read(lines)
			fail = false
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if !worked {
			if failedJob != 0 {
				t.Fatalf("lost retry for job %d", failedJob)
			}
			trace.Owners = read("SELECT CASE WHEN retired THEN -id ELSE id END FROM orders ORDER BY id")
			trace.Remaining = read(lines)
			slices.SortFunc(trace.Batches, slices.Compare)
			return trace
		}
	}
	t.Fatal("queue did not drain")
	return trace
}

func TestRailsAsyncDestroy(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	src, err := os.ReadFile("testdata/destroy_async.rb")
	if err != nil {
		t.Fatal(err)
	}
	_, out := railsComparison(t, string(src), "RUBYLIB="+root+"/activejob/lib")
	want := expectedDestruction()
	// Rails deletes by captured ID alone and commits earlier children separately.
	want["move"] = want["hard"]
	retry := want["retry"]
	retry.Partial = []int{2, 3, 4}
	want["retry"] = retry
	var got map[string]destroyTrace
	if err := json.Unmarshal(out, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v: %s want %+v", err, out, want)
	}
}

func (r destructionRun) blockedCleanup(t *testing.T, db *pgxpool.Pool, change string, commit bool, destroy func(destructionTx, destruction) (bool, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	writer, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.RollbackContext(ctx, t, writer)
	if _, execErr := writer.Exec(ctx, change); execErr != nil {
		t.Fatal(execErr)
	}
	pid := make(chan uint32, 1)
	done := make(chan error, 1)
	go func() {
		worked, pollErr := r.poll(func(tx destructionTx, _ int64, b destruction) error {
			ids, idsErr := tx.ids("SELECT pg_backend_pid()")
			if idsErr != nil {
				return idsErr
			}
			if len(ids) != 1 {
				return fmt.Errorf("expected one PostgreSQL backend ID, got %v", ids)
			}
			backend := ids[0]
			if backend < 1 || backend > math.MaxInt32 {
				return fmt.Errorf("invalid PostgreSQL backend ID: %v", ids)
			}
			pid <- uint32(backend)
			_, idsErr = destroy(tx, b)
			return idsErr
		})
		if !worked && pollErr == nil {
			pollErr = errors.New("cleanup not claimed")
		}
		done <- pollErr
	}()
	select {
	case id := <-pid:
		testdb.WaitForBlock(t, ctx, writer, id, done)
	case doneErr := <-done:
		t.Fatal("early cleanup", doneErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if commit {
		err = writer.Commit(ctx)
	} else {
		err = writer.Rollback(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
