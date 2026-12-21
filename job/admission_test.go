//go:build !grail_sqlite

package job

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func advisoryCount(t *testing.T, ctx context.Context, tx pgx.Tx) int {
	t.Helper()
	var n int
	check(t, tx.QueryRow(ctx, "SELECT count(*) FROM pg_locks WHERE pid=pg_backend_pid() AND locktype='advisory'").Scan(&n))
	return n
}

func TestImmediateAdmissionLockBudget(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "rebuild"
	const size = 1000
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error {
		entries := make([]Entry[int], size)
		for i := range entries {
			entries[i] = Entry[int]{Value: i, Options: Options{Batch: id, Concurrency: Concurrency{Key: fmt.Sprint(i)}}}
		}
		if err := q.EnqueueBatch(ctx, tx, entries); err != nil {
			return err
		}
		native, err := pg.Unwrap(tx)
		if err != nil {
			return err
		}
		if locks := advisoryCount(t, ctx, native); locks != 0 {
			t.Errorf("insert held %d advisory locks", locks)
		}
		return nil
	})
	check(t, err)
	// Repeat the same keys to cover conflicts against committed reservations.
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		entries := make([]Entry[int], size)
		for i := range entries {
			entries[i] = Entry[int]{Value: i, Options: Options{Concurrency: Concurrency{Key: fmt.Sprint(i)}}}
		}
		check(t, q.EnqueueBatch(ctx, pg.WrapTx(tx), entries))
		stats, err := q.Stats(ctx, pg.Wrap(tx))
		check(t, err)
		if stats.Blocked != size || stats.Ready != size || advisoryCount(t, ctx, tx) != 0 {
			t.Fatal(stats)
		}
		// A failed member releases its slot before the next member can run.
		_, err = tx.Exec(ctx, "UPDATE grail_jobs.pending SET claim_token=id::text, attempts=1, available_at=now()+interval '1 minute' WHERE batch_id=$1", id)
		check(t, err)
		_, err = tx.Exec(ctx, "UPDATE grail_jobs.pending SET claim_token=NULL, failed_at=now() WHERE batch_id=$1", id)
		check(t, err)
		stats, err = q.Stats(ctx, pg.Wrap(tx))
		check(t, err)
		if stats.Failed != size || stats.Ready != size || stats.Blocked != 0 || advisoryCount(t, ctx, tx) != 0 {
			t.Fatal(stats)
		}
		_, err = tx.Exec(ctx, "DELETE FROM grail_jobs.pending")
		check(t, err)
		var remaining int
		check(t, tx.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.key_limits").Scan(&remaining))
		if remaining != 0 || advisoryCount(t, ctx, tx) != 0 {
			t.Fatal(remaining)
		}
		return nil
	}))
}

func TestAdmissionUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "jobs"
	opt := Options{Concurrency: Concurrency{Key: "key"}}
	conn, err := db.Acquire(ctx)
	check(t, err)
	defer conn.Release()
	check(t, pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, opt)
	}))
	// Reuse a backend with cached statements across both table changes.
	upgradeCycle(t, db, func() {
		tx, err := conn.Begin(ctx)
		check(t, err)
		check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 3, opt))
		if n := advisoryCount(t, ctx, tx); n != 0 {
			t.Errorf("held %d advisory locks", n)
		}
		check(t, tx.Rollback(ctx))
		stats, err := q.Stats(ctx, pg.Wrap(conn))
		check(t, err)
		if stats.Ready != 1 || stats.Blocked != 1 {
			t.Fatal(stats)
		}
	})
}

func TestCallbackVisibleKeyLock(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "notify"
	key := Concurrency{Key: "team"}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueWith(ctx, pg.WrapTx(tx), 1, Options{At: time.Now().Add(time.Hour), Concurrency: key})
	}))
	holder, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, holder)
	_, err = holder.Exec(ctx, "SELECT digest FROM grail_jobs.key_limits FOR UPDATE")
	check(t, err)
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "notify", Concurrency: key}}, nil)
	check(t, err)
	status, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if status.CallbackError != "55P03" || status.FinishedAt != nil {
		t.Fatal(status)
	}
	check(t, holder.Rollback(ctx))
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "SET LOCAL lock_timeout='3s'")
		check(t, err)
		n, err := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, pg.Wrap(tx))
		check(t, err)
		var timeout string
		check(t, tx.QueryRow(ctx, "SHOW lock_timeout").Scan(&timeout))
		if timeout != "3s" || n != 1 || advisoryCount(t, ctx, tx) != 0 {
			t.Fatal(timeout, n)
		}
		return nil
	}))
}

// The last holder can remove the limit row in the same transaction as
// acknowledgement. A waiting insert must either inherit it or recreate it.
func TestAdmissionDuringLastRelease(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	const q Queue[int] = "handoff"
	for _, commit := range []bool{true, false} {
		t.Run(fmt.Sprint(commit), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			opts := Options{Concurrency: Concurrency{Key: fmt.Sprint(commit)}}
			check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueWith(ctx, pg.WrapTx(tx), 1, opts) }))
			tx, err := db.Begin(ctx)
			check(t, err)
			defer testdb.Rollback(t, tx)
			key := opts.Concurrency.digest(string(q))
			_, err = tx.Exec(ctx, "DELETE FROM grail_jobs.pending WHERE concurrency_key=$1", key)
			check(t, err)
			other, err := db.Acquire(ctx)
			check(t, err)
			defer other.Release()
			pid := other.Conn().PgConn().PID()
			done := make(chan error, 1)
			go func() {
				done <- pgx.BeginFunc(ctx, other, func(other pgx.Tx) error { return q.EnqueueWith(ctx, pg.WrapTx(other), 2, opts) })
			}()
			testdb.WaitForBlock(t, ctx, tx, pid, done)
			if commit {
				check(t, tx.Commit(ctx))
			} else {
				check(t, tx.Rollback(ctx))
			}
			check(t, <-done)
			var ready, waiting int
			check(t, db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE slot IS NOT NULL),count(*) FILTER (WHERE blocked)
 FROM grail_jobs.pending p JOIN grail_jobs.key_limits l ON p.concurrency_key=l.digest WHERE l.digest=$1`, key).Scan(&ready, &waiting))
			if ready != 1 || commit && waiting != 0 || !commit && waiting != 1 {
				t.Fatal(ready, waiting)
			}
		})
	}
}

func TestDispatchSkipsLockedCapacity(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "mail"
	key := Concurrency{Key: "first"}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for i, c := range []Concurrency{key, {Key: "second"}, {Key: "third"}} {
			if err := q.EnqueueWith(ctx, pg.WrapTx(tx), i, Options{Concurrency: c, At: time.Now().Add(time.Hour)}); err != nil {
				return err
			}
		}
		return nil
	}))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	holder, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, holder)
	_, err = holder.Exec(ctx, "SELECT FROM grail_jobs.key_limits WHERE digest=$1 FOR UPDATE", key.digest(string(q)))
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		n, dispatchNextErr := q.DispatchNext(ctx, pg.Wrap(tx), 2)
		if dispatchNextErr != nil || n != 2 {
			t.Fatal(n, dispatchNextErr)
		}
		n, dispatchNextErr = (Dispatcher{}).DispatchNext(ctx, pg.Wrap(tx))
		if dispatchNextErr != nil || n != 0 || advisoryCount(t, ctx, tx) != 0 {
			t.Fatal(n, dispatchNextErr)
		}
		return nil
	}))
	check(t, holder.Rollback(ctx))
	n, err := (Dispatcher{}).DispatchNext(ctx, pg.Wrap(db))
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestDispatchCapacityUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "waiting"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, Options{Concurrency: Concurrency{Key: "one"}})
	}))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now()-interval '1 second' WHERE slot IS NOT NULL")
	check(t, err)
	upgradeCycle(t, db, func() {
		tx, err := db.Begin(ctx)
		check(t, err)
		n, err := (Dispatcher{BatchSize: 1}).DispatchNext(ctx, pg.Wrap(tx))
		check(t, err)
		var owner int
		check(t, tx.QueryRow(ctx, "SELECT payload::int FROM grail_jobs.pending WHERE slot IS NOT NULL").Scan(&owner))
		check(t, tx.Rollback(ctx))
		if n != 0 || owner != 2 {
			t.Fatalf("owner %d, scheduled %d", owner, n)
		}
	})
}
