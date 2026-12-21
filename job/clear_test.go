package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestClearReadyBatchEvents(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "clear"
	first, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueBatch(ctx, tx, []Entry[int]{{1, Options{Batch: id}}, {2, Options{Batch: id}}, {3, Options{Batch: id, At: time.Now().Add(time.Hour)}}, {4, Options{}}})
	})
	check(t, err)
	second, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "finish"}}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueAllWith(ctx, tx, []int{5, 6, 7}, Options{Batch: id})
	})
	check(t, err)
	*events = nil
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	n, err := q.clearReady(ctx, pg.WrapTx(tx))
	check(t, err)
	if n != 6 {
		t.Fatal(n)
	}
	checkKinds(t, *events, BatchProgress, FinishBatch, ClearReady)
	for _, e := range *events {
		if e.Queue != "clear" || e.JobID != 0 || !e.InTransaction || e.Err != nil {
			t.Fatal(e)
		}
	}
	if e := (*events)[0]; e.BatchID != first || e.Affected != 2 || e.CompletedJobs != 2 || e.PendingJobs != 1 || e.TotalJobs != 3 {
		t.Fatal(e)
	}
	if e := (*events)[1]; e.BatchID != second || e.Affected != 3 || e.CompletedJobs != 3 || e.PendingJobs != 0 {
		t.Fatal(e)
	}
	if e := (*events)[2]; e.Affected != 6 || e.BatchID != 0 {
		t.Fatal(e)
	}
	check(t, tx.Rollback(ctx))
	status, err := jobadmin.Batch(ctx, pg.Wrap(db), second)
	check(t, err)
	if status.Pending != 3 || status.FinishedAt != nil {
		t.Fatal(status)
	}
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT no_finish CHECK (queue<>'finish')")
	check(t, err)
	*events = nil
	n, err = q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	checkKinds(t, *events, BatchProgress, BatchProgressError, ClearReady)
	if e := (*events)[1]; n != 6 || e.BatchID != second || e.CallbackError != "23514" || e.Affected != 3 || e.InTransaction || e.Err != nil {
		t.Fatal(n, e)
	}
}

func TestClearReadyCommitFailure(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "clear"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueAllWith(ctx, tx, []int{1, 2, 3, 4}, Options{Batch: id})
	})
	check(t, err)
	_, err = db.Exec(ctx, `CREATE FUNCTION refuse_delete() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'reject commit'; END $$;
 CREATE CONSTRAINT TRIGGER refuse_delete AFTER DELETE ON grail_jobs.pending
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (old.payload::int=3) EXECUTE FUNCTION refuse_delete()`)
	check(t, err)
	*events = nil
	n, err := q.ClearReadyInBatches(ctx, pg.Wrap(db), 2)
	if err == nil || n != 2 {
		t.Fatal(n, err)
	}
	checkKinds(t, *events, BatchProgress, ClearReady)
	if e := (*events)[0]; e.BatchID != id || e.CompletedJobs != 2 || e.Affected != 2 || e.InTransaction {
		t.Fatal(e)
	}
	if e := (*events)[1]; e.Err == nil || e.Affected != 2 {
		t.Fatal(e)
	}
	*events = nil
	n, err = q.clearReady(ctx, pg.Wrap(db))
	if err == nil || n != 0 {
		t.Fatal(n, err)
	}
	checkKinds(t, *events, ClearReady)
	_, err = db.Exec(ctx, "DROP TRIGGER refuse_delete ON grail_jobs.pending; ALTER VIEW grail_jobs.batch_status RENAME TO unavailable")
	check(t, err)
	*events = nil
	n, err = q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	checkKinds(t, *events, BatchProgressError, ClearReady)
	if e := (*events)[0]; n != 2 || e.Err == nil || e.BatchID != id || e.Affected != 2 {
		t.Fatal(n, e)
	}
	var finished bool
	check(t, db.QueryRow(ctx, "SELECT finished_at IS NOT NULL FROM grail_jobs.batches WHERE id=$1", id).Scan(&finished))
	if !finished {
		t.Fatal("observation undid delete")
	}
}

func TestFailureAdministrationPreservesBatch(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "failures"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueAllWith(ctx, tx, []int{1, 2}, Options{Batch: id})
	})
	check(t, err)
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "stop", Attempts: 1, Match: func(error) bool { return true }}}}
	cause := errors.New("failed")
	for range 2 {
		_, workOneTxErr := pollOne(ctx, db, r.HandleTx(func(context.Context, record.Tx, int64, int) error { return cause }))
		if !errors.Is(workOneTxErr, cause) {
			t.Fatal(workOneTxErr)
		}
	}
	failures, err := q.Failures(ctx, pg.Wrap(db), 0, 2)
	check(t, err)
	if len(failures) != 2 {
		t.Fatal(failures)
	}
	*events = nil
	_, err = q.Retry(ctx, pg.Wrap(db), failures[0].ID)
	check(t, err)
	_, err = q.Discard(ctx, pg.Wrap(db), failures[1].ID)
	check(t, err)
	_, err = q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	checkKinds(t, *events, RetryFailures, DiscardFailures, ClearReady)
	for _, e := range *events {
		if e.Affected != 1 {
			t.Fatal(e)
		}
	}
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.Failed != 2 || b.Total != 2 || b.FinishedAt == nil || b.Failed == 0 {
		t.Fatal(b)
	}
}

func TestClearReadyObserver(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	db := testdb.Postgres(t, Migrations())
	const q Queue[int] = "legacy"
	for i := range 2 {
		check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
		var n int64
		var err error
		if i == 0 {
			n, err = q.clearReady(ctx, pg.Wrap(db))
		} else {
			n, err = q.ClearReadyInBatches(ctx, pg.Wrap(db), 1)
		}
		if n != 1 || err != nil {
			t.Fatal(n, err)
		}
	}
	checkKinds(t, *events, Enqueue, ClearReady, Enqueue, ClearReady)
}

func TestConcurrentQueueClears(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Different queues share a batch. Only the transaction folding its last
	// counter may report completion, even when both clear at once.
	queues := []Queue[int]{"one", "two"}
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "done"}}, func(tx record.Tx, id BatchID) error {
		for _, q := range queues {
			if err := q.EnqueueAllWith(ctx, tx, make([]int, 32), Options{Batch: id}); err != nil {
				return err
			}
		}
		return nil
	})
	check(t, err)
	type result struct {
		err    error
		events []Event
		n      int64
	}
	done := make(chan result, len(queues))
	for _, q := range queues {
		go func() {
			var r result
			observed := WithObserver(ctx, func(_ context.Context, e Event) { r.events = append(r.events, e) })
			r.n, r.err = q.ClearReadyInBatches(observed, pg.Wrap(db), 16)
			done <- r
		}()
	}
	var finishes int
	for range queues {
		r := <-done
		check(t, r.err)
		if r.n != 32 || len(r.events) != 3 || r.events[2].Kind != ClearReady || r.events[2].Affected != 32 {
			t.Fatal(r)
		}
		for _, e := range r.events[:2] {
			if e.BatchID != id || e.TotalJobs != 64 || e.Affected != 16 || e.PendingJobs+e.CompletedJobs != 64 {
				t.Fatal(e)
			}
			if e.Kind == FinishBatch {
				finishes++
				if e.PendingJobs != 0 {
					t.Fatal(e)
				}
			} else if e.Kind != BatchProgress || e.PendingJobs == 0 {
				t.Fatal(e)
			}
		}
	}
	stats, err := Queue[any]("done").Stats(ctx, pg.Wrap(db))
	check(t, err)
	if finishes != 1 || stats.Ready != 1 {
		t.Fatal(finishes, stats)
	}
}

func TestClearFailurePreservesTransactionSemantics(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "reject"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	_, err := db.Exec(ctx, `CREATE FUNCTION reject_clear() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'cannot delete'; END $$;
 CREATE TRIGGER reject_clear BEFORE DELETE ON grail_jobs.pending FOR EACH ROW EXECUTE FUNCTION reject_clear()`)
	check(t, err)
	for _, call := range []context.Context{t.Context(), ctx} {
		tx, err := db.Begin(call)
		check(t, err)
		defer testdb.Rollback(t, tx)
		if _, err := q.clearReady(call, pg.WrapTx(tx)); err == nil {
			t.Fatal("expected delete error")
		}
		if err := tx.Commit(call); !errors.Is(err, pgx.ErrTxCommitRollback) {
			t.Fatal(err)
		}
	}
	checkKinds(t, *events, Enqueue, ClearReady)
	if e := (*events)[1]; e.Err == nil || !e.InTransaction || e.Affected != 0 {
		t.Fatal(e)
	}
}

// clearReady deletes only unclaimed jobs already due at statement start.
// Blocked, scheduled, leased (including expired leases) and failed jobs survive.
func (q Queue[T]) clearReady(ctx context.Context, db record.DB) (affected int64, err error) {
	defer observeChange(ctx, db, string(q), ClearReady, 0)(&affected, &err)
	// Match only the row version visible at statement start so a new
	// admission of the same job during a lock wait survives.
	const remove = `DELETE FROM grail_jobs.pending p
 USING (
 SELECT id,ctid` + readyRows + ` AND available_at<=statement_timestamp()
 ORDER BY admission_id,id FOR UPDATE
 ) s WHERE p.id=s.id AND p.ctid=s.ctid`
	observed := observer(ctx)
	if observed != nil {
		result, clearErr := q.observedClear(ctx, db, remove, string(q))
		return result.count, clearErr
	}
	tag, err := db.Exec(ctx, remove, string(q))
	return tag, err
}
