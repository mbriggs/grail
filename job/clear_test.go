package job

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
	"grail/migrate"
)

func TestClearReadyBatchEvents(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "clear"
	first, err := StartBatch(ctx, db, BatchOptions{}, func(tx pgx.Tx, id BatchID) error {
		return q.EnqueueBatch(ctx, tx, []Entry[int]{{1, Options{Batch: id}}, {2, Options{Batch: id}}, {3, Options{Batch: id, At: time.Now().Add(time.Hour)}}, {4, Options{}}})
	})
	check(t, err)
	second, err := StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: "finish"}}, func(tx pgx.Tx, id BatchID) error {
		return q.EnqueueAllWith(ctx, tx, []int{5, 6, 7}, Options{Batch: id})
	})
	check(t, err)
	*events = nil
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	n, err := q.Admin().ClearReady(ctx, tx)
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
	status, err := second.Status(ctx, db)
	check(t, err)
	if status.Pending != 3 || status.FinishedAt != nil {
		t.Fatal(status)
	}
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT no_finish CHECK (queue<>'finish')")
	check(t, err)
	*events = nil
	n, err = q.Admin().ClearReady(ctx, db)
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
	id, err := StartBatch(ctx, db, BatchOptions{}, func(tx pgx.Tx, id BatchID) error {
		return q.EnqueueAllWith(ctx, tx, []int{1, 2, 3, 4}, Options{Batch: id})
	})
	check(t, err)
	_, err = db.Exec(ctx, `CREATE FUNCTION refuse_delete() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'reject commit'; END $$;
 CREATE CONSTRAINT TRIGGER refuse_delete AFTER DELETE ON grail_jobs.pending
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (old.payload::int=3) EXECUTE FUNCTION refuse_delete()`)
	check(t, err)
	*events = nil
	n, err := q.Admin().ClearReadyInBatches(ctx, db, 2)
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
	n, err = q.Admin().ClearReady(ctx, db)
	if err == nil || n != 0 {
		t.Fatal(n, err)
	}
	checkKinds(t, *events, ClearReady)
	_, err = db.Exec(ctx, "DROP TRIGGER refuse_delete ON grail_jobs.pending; ALTER VIEW grail_jobs.batch_status RENAME TO unavailable")
	check(t, err)
	*events = nil
	n, err = q.Admin().ClearReady(ctx, db)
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
	id, err := StartBatch(ctx, db, BatchOptions{}, func(tx pgx.Tx, id BatchID) error {
		return q.EnqueueAllWith(ctx, tx, []int{1, 2}, Options{Batch: id})
	})
	check(t, err)
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "stop", Attempts: 1, Match: func(error) bool { return true }}}}
	cause := errors.New("failed")
	for range 2 {
		_, err := r.WorkOneTx(ctx, db, func(context.Context, pgx.Tx, int64, int) error { return cause })
		if !errors.Is(err, cause) {
			t.Fatal(err)
		}
	}
	failures, err := q.Admin().Failures(ctx, db, 0, 2)
	check(t, err)
	if len(failures) != 2 {
		t.Fatal(failures)
	}
	*events = nil
	_, err = q.Admin().Retry(ctx, db, failures[0].ID)
	check(t, err)
	_, err = q.Admin().Discard(ctx, db, failures[1].ID)
	check(t, err)
	_, err = q.Admin().ClearReady(ctx, db)
	check(t, err)
	checkKinds(t, *events, RetryFailures, DiscardFailures, ClearReady)
	for _, e := range *events {
		if e.Affected != 1 {
			t.Fatal(e)
		}
	}
	b, err := id.Status(ctx, db)
	check(t, err)
	if b.Failed != 2 || b.Total != 2 || b.State() != BatchFailed {
		t.Fatal(b)
	}
}

func TestClearReadyLegacyObserver(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	db := testdb.Postgres(t, Migrations())
	r := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	check(t, r.To(ctx, 8))
	const q Queue[int] = "legacy"
	for i := range 2 {
		check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, 1) }))
		var n int64
		var err error
		if i == 0 {
			n, err = q.Admin().ClearReady(ctx, db)
		} else {
			n, err = q.Admin().ClearReadyInBatches(ctx, db, 1)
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
	id, err := StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: "done"}}, func(tx pgx.Tx, id BatchID) error {
		for _, q := range queues {
			if err := q.EnqueueAllWith(ctx, tx, make([]int, 32), Options{Batch: id}); err != nil {
				return err
			}
		}
		return nil
	})
	check(t, err)
	type result struct {
		events []Event
		n      int64
		err    error
	}
	done := make(chan result, len(queues))
	for _, q := range queues {
		go func() {
			var r result
			observed := WithObserver(ctx, func(_ context.Context, e Event) { r.events = append(r.events, e) })
			r.n, r.err = q.Admin().ClearReadyInBatches(observed, db, 16)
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
	stats, err := Admin("done").Stats(ctx, db)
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
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, 1) }))
	_, err := db.Exec(ctx, `CREATE FUNCTION reject_clear() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'cannot delete'; END $$;
 CREATE TRIGGER reject_clear BEFORE DELETE ON grail_jobs.pending FOR EACH ROW EXECUTE FUNCTION reject_clear()`)
	check(t, err)
	for _, call := range []context.Context{t.Context(), ctx} {
		tx, err := db.Begin(call)
		check(t, err)
		defer tx.Rollback(context.Background())
		if _, err := q.Admin().ClearReady(call, tx); err == nil {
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
