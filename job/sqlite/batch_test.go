package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestBatchLifecycle(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "members"
	opts := BatchOptions{Description: "daily", Metadata: map[string]int{"report": 42}, OnSuccess: BatchCallback{Queue: "success"}, OnFailure: BatchCallback{Queue: "failure"}, OnFinish: BatchCallback{Queue: "finish"}}
	add := func(tx *sqlite.Tx, id job.BatchID) error {
		b, err := BatchStatus(ctx, tx, id)
		if err != nil || b.State() != job.BatchPending {
			t.Fatal(b, err)
		}
		if _, err := BatchStatus(ctx, other, id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		for _, v := range []int{1, 2} {
			if err := q.EnqueueWith(ctx, tx, v, Options{Batch: id}); err != nil {
				return err
			}
		}
		return nil
	}
	stop := errors.New("rollback")
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		_, err := StartBatchTx(ctx, tx, opts, func(child *sqlite.Tx, id job.BatchID) error {
			if err := add(child, id); err != nil {
				return err
			}
			return stop
		})
		if !errors.Is(err, stop) {
			t.Fatal(err)
		}
		_, err = StartBatchTx(ctx, tx, opts, add)
		mustOK(t, err)
		return 0, stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	checkCounts(t, db, q, job.Stats{})
	id, err := StartBatch(ctx, db, opts, add)
	mustOK(t, err)
	mustOK(t, q.EnqueueWith(ctx, other, 3, Options{Batch: id}))
	mustOK(t, q.Enqueue(ctx, other, 4))
	if ok, err := q.PollTx(db, func(context.Context, *sqlite.Tx, int64, int) error { return nil })(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	b, err := BatchStatus(ctx, other, id)
	if err != nil || b.Total != 3 || b.Completed != 1 || b.Pending != 2 || b.Progress() != 33.33 || b.State() != job.BatchEnqueued {
		t.Fatal(b, err)
	}
	if n, err := q.ClearReadyInBatches(ctx, db, 2); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if ok, err := BatchMaintenance(other)(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := q.EnqueueWith(ctx, db, 5, Options{Batch: id}); !errors.Is(err, job.ErrBatchFinished) {
		t.Fatal(err)
	}
	b, err = BatchStatus(ctx, db, id)
	if err != nil || b.State() != job.BatchCompleted || b.Progress() != 100 || b.Completed != 3 {
		t.Fatal(b, err)
	}
	if n, err := ClearBatches(ctx, db, time.Now().Add(time.Hour), 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var last int64
	for _, cb := range []Queue[job.BatchResult]{"success", "finish", "failure"} {
		ok, err := cb.Poll(db, func(_ context.Context, jid int64, r job.BatchResult) error {
			if jid <= last || r.ID != id || r.Completed != 3 || r.Failed != 0 || r.Total != 3 || r.Description != "daily" || string(r.Metadata) != `{"report":42}` || !r.FinishedAt.Equal(*b.FinishedAt) {
				t.Fatal(jid, r)
			}
			last = jid
			return nil
		})(ctx)
		if ok != (cb != "failure") || err != nil {
			t.Fatal(ok, err)
		}
	}
}

func TestBatchRetry(t *testing.T) {
	ctx := t.Context()
	db, _ := openQueue(t)
	const q Queue[int] = "members"
	const failed Queue[job.BatchNotification[[]int]] = "failed"
	args := []int{17}
	cb, err := Callback(failed, args, Options{Concurrency: job.Concurrency{Key: "tenant"}})
	mustOK(t, err)
	args[0] = 9
	id, err := StartBatch(ctx, db, BatchOptions{OnFailure: cb, OnFinish: BatchCallback{Queue: "finish"}}, func(tx *sqlite.Tx, id job.BatchID) error {
		limit := job.Concurrency{Key: "print", DiscardOnConflict: true}
		for i := range 2 {
			if err := q.EnqueueWith(ctx, tx, i, Options{Batch: id, Concurrency: limit}); err != nil {
				return err
			}
		}
		return nil
	})
	mustOK(t, err)
	broken := errors.New("offline")
	poll := Runner[int]{Queue: q, Attempts: 2, Wait: time.Hour}.Poll(db, func(context.Context, int64, int) error { return broken })
	for pending := int64(1); pending >= 0; pending-- {
		if ok, err := poll(ctx); !ok || !errors.Is(err, broken) {
			t.Fatal(ok, err)
		}
		b, err := BatchStatus(ctx, db, id)
		if err != nil || b.Pending != pending || b.Failed != 1-pending || b.Total != 2 || b.Completed != 1 {
			t.Fatal(b, err)
		}
		expire(t, db)
	}
	fs, err := q.Failures(ctx, db, 0, 1)
	if err != nil || len(fs) != 1 {
		t.Fatal(fs, err)
	}
	if ok, err := q.Retry(ctx, db, fs[0].FailureID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if n, err := q.ClearReady(ctx, db); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := SweepBatches(ctx, db, 1); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	b, err := BatchStatus(ctx, db, id)
	if err != nil || b.State() != job.BatchFailed || b.Failed != 1 {
		t.Fatal(b, err)
	}
	if n, err := ClearBatches(ctx, db, time.Now().Add(time.Hour), 100); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	ok, err := failed.Poll(db, func(_ context.Context, _ int64, v job.BatchNotification[[]int]) error {
		if v.ID != id || v.Total != 2 || v.Failed != 1 || v.Completed != 1 || len(v.Arguments) != 1 || v.Arguments[0] != 17 {
			t.Fatal(v)
		}
		return nil
	})(ctx)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestBatchRecovery(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	_, err := db.ExecContext(ctx, `CREATE TRIGGER reject_finish BEFORE INSERT ON grail_jobs_pending WHEN new.queue='finish' BEGIN SELECT RAISE(ABORT,'private'); END`)
	mustOK(t, err)
	opts := BatchOptions{OnSuccess: BatchCallback{Queue: "success"}, OnFinish: BatchCallback{Queue: "finish"}}
	id, err := StartBatch(ctx, db, opts, nil)
	mustOK(t, err)
	b, err := BatchStatus(ctx, db, id)
	if err != nil || b.State() != job.BatchEnqueued || b.CallbackError != "enqueue failed" || b.Progress() != 0 {
		t.Fatal(b, err)
	}
	checkCounts(t, db, Queue[int]("success"), job.Stats{})
	_, err = db.ExecContext(ctx, "DROP TRIGGER reject_finish; UPDATE grail_jobs_batches SET retry_at=0")
	mustOK(t, err)
	// Both finalizers saw an empty batch. A late addition commits before either writes.
	const q Queue[int] = "late"
	mustOK(t, q.EnqueueWith(ctx, db, 1, Options{Batch: id}))
	run := func(pool *sql.DB) (bool, error) {
		return sqlite.Transaction(ctx, pool, func(tx *sqlite.Tx) (bool, error) { return finish(ctx, tx, id) })
	}
	if ok, err := run(other); ok || err != nil {
		t.Fatal(ok, err)
	}
	if n, err := q.ClearReady(ctx, db); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	results := make(chan bool, 2)
	for _, pool := range []*sql.DB{db, other} {
		_, err := pool.ExecContext(ctx, "PRAGMA busy_timeout=5000")
		mustOK(t, err)
		go func() {
			ok, err := run(pool)
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}()
	}
	first, second := <-results, <-results
	if first == second {
		t.Fatal("expected one finalizer")
	}
	b, err = BatchStatus(ctx, db, id)
	if err != nil || b.State() != job.BatchCompleted || b.CallbackError != "" || b.Completed != 1 {
		t.Fatal(b, err)
	}
	for _, q := range []Queue[int]{"success", "finish"} {
		if n, err := q.ClearReady(ctx, db); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
}
