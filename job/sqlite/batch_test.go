package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestBatchLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "members"
	opts := BatchOptions{Description: "daily", Metadata: map[string]int{"report": 42}, OnSuccess: BatchCallback{Queue: "success"}, OnFailure: BatchCallback{Queue: "failure"}, OnFinish: BatchCallback{Queue: "finish"}}
	add := func(tx record.Tx, id job.BatchID) error {
		b, err := jobadmin.Batch(ctx, tx, id)
		if err != nil || b.StartedAt != nil || b.FinishedAt != nil {
			t.Fatal(b, err)
		}
		if _, err := jobadmin.Batch(ctx, sqlite.Wrap(other), id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		for _, v := range []int{1, 2} {
			if err := q.EnqueueWith(ctx, tx, v, job.Options{Batch: id}); err != nil {
				return err
			}
		}
		return nil
	}
	stop := errors.New("rollback")
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		_, err := StartBatch(ctx, tx, opts, func(child record.Tx, id job.BatchID) error {
			if err := add(child, id); err != nil {
				return err
			}
			return stop
		})
		if !errors.Is(err, stop) {
			t.Fatal(err)
		}
		_, err = StartBatch(ctx, tx, opts, add)
		mustOK(t, err)
		return 0, stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	checkCounts(t, db, q, job.Stats{})
	id, err := StartBatch(ctx, records, opts, add)
	mustOK(t, err)
	mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(other), 3, job.Options{Batch: id}))
	mustOK(t, q.Submit(ctx, sqlite.Wrap(other), 4))
	if ok, pollTxErr := q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }).mustPoll(t, db)(ctx); !ok || pollTxErr != nil {
		t.Fatal(ok, pollTxErr)
	}
	b, err := jobadmin.Batch(ctx, sqlite.Wrap(other), id)
	if err != nil || b.Total != 3 || b.Completed != 1 || b.Pending != 2 || b.Progress() != 33.33 || b.StartedAt == nil || b.FinishedAt != nil {
		t.Fatal(b, err)
	}
	if n, clearReadyInBatchesErr := q.ClearReadyInBatches(ctx, records, 2); clearReadyInBatchesErr != nil || n != 3 {
		t.Fatal(n, clearReadyInBatchesErr)
	}
	if ok, batchMaintenanceErr := (Dispatcher{}).BatchMaintenance(sqlite.Wrap(other))(ctx); !ok || batchMaintenanceErr != nil {
		t.Fatal(ok, batchMaintenanceErr)
	}
	if submitErr := q.SubmitWith(ctx, records, 5, job.Options{Batch: id}); !errors.Is(submitErr, job.ErrBatchFinished) {
		t.Fatal(submitErr)
	}
	b, err = jobadmin.Batch(ctx, records, id)
	if err != nil || b.FinishedAt == nil || b.Failed != 0 || b.Progress() != 100 || b.Completed != 3 {
		t.Fatal(b, err)
	}
	if n, err := jobadmin.ClearBatches(ctx, records, time.Now().Add(time.Hour), 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var last int64
	for _, cb := range []Queue[job.BatchResult]{"success", "finish", "failure"} {
		ok, err := cb.Handle(func(_ context.Context, jid int64, r job.BatchResult) error {
			if jid <= last || r.ID != id || r.Completed != 3 || r.Failed != 0 || r.Total != 3 || r.Description != "daily" || string(r.Metadata) != `{"report":42}` || !r.FinishedAt.Equal(*b.FinishedAt) {
				t.Fatal(jid, r)
			}
			last = jid
			return nil
		}).mustPoll(t, db)(ctx)
		if ok != (cb != "failure") || err != nil {
			t.Fatal(ok, err)
		}
	}
}

func TestBatchRetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "members"
	const failed Queue[job.BatchNotification[[]int]] = "failed"
	args := []int{17}
	cb, err := Callback(failed, args, job.Options{Concurrency: job.Concurrency{Key: "tenant"}})
	mustOK(t, err)
	args[0] = 9
	id, err := StartBatch(ctx, records, BatchOptions{OnFailure: cb, OnFinish: BatchCallback{Queue: "finish"}}, func(tx record.Tx, id job.BatchID) error {
		limit := job.Concurrency{Key: "print", DiscardOnConflict: true}
		for i := range 2 {
			if enqueueWithErr := q.EnqueueWith(ctx, tx, i, job.Options{Batch: id, Concurrency: limit}); enqueueWithErr != nil {
				return enqueueWithErr
			}
		}
		return nil
	})
	mustOK(t, err)
	broken := errors.New("offline")
	poll := Runner[int]{Queue: q, Attempts: 2, Wait: time.Hour}.Handle(func(context.Context, int64, int) error { return broken }).mustPoll(t, db)
	var progress []job.Event
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.BatchProgress || e.Kind == job.FinishBatch {
			progress = append(progress, e)
		}
	})
	for pending := int64(1); pending >= 0; pending-- {
		if ok, pollErr := poll(ctx); !ok || !errors.Is(pollErr, broken) {
			t.Fatal(ok, pollErr)
		}
		b, batchStatusErr := jobadmin.Batch(ctx, records, id)
		if batchStatusErr != nil || b.Pending != pending || b.Failed != 1-pending || b.Total != 2 || b.Completed != 1 {
			t.Fatal(b, batchStatusErr)
		}
		if int64(len(progress)) != 1-pending {
			t.Fatal(progress)
		}
		expire(t, db)
	}
	fs, err := q.Failures(ctx, records, 0, 1)
	if err != nil || len(fs) != 1 {
		t.Fatal(fs, err)
	}
	if ok, retryErr := q.Retry(ctx, records, fs[0].FailureID); !ok || retryErr != nil {
		t.Fatal(ok, retryErr)
	}
	if n, clearReadyErr := q.clearReady(ctx, db); n != 1 || clearReadyErr != nil {
		t.Fatal(n, clearReadyErr)
	}
	if n, sweepBatchesErr := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, records); n != 1 || sweepBatchesErr != nil {
		t.Fatal(n, sweepBatchesErr)
	}
	if len(progress) != 2 || progress[1].Kind != job.FinishBatch {
		t.Fatal(progress)
	}
	for _, e := range progress {
		if e.BatchID != id || e.PendingJobs != 0 || e.FailedJobs != 1 || e.TotalJobs != 2 || e.CompletedJobs != 1 {
			t.Fatal(e)
		}
	}
	b, err := jobadmin.Batch(ctx, records, id)
	if err != nil || b.FinishedAt == nil || b.Failed == 0 || b.Failed != 1 {
		t.Fatal(b, err)
	}
	if n, clearBatchesErr := jobadmin.ClearBatches(ctx, records, time.Now().Add(time.Hour), 100); clearBatchesErr != nil || n != 0 {
		t.Fatal(n, clearBatchesErr)
	}
	ok, err := failed.Handle(func(_ context.Context, _ int64, v job.BatchNotification[[]int]) error {
		if v.ID != id || v.Total != 2 || v.Failed != 1 || v.Completed != 1 || len(v.Arguments) != 1 || v.Arguments[0] != 17 {
			t.Fatal(v)
		}
		return nil
	}).mustPoll(t, db)(ctx)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestBatchRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	_, err := db.ExecContext(ctx, `CREATE TRIGGER reject_finish BEFORE INSERT ON grail_jobs_pending WHEN new.queue='finish' BEGIN SELECT RAISE(ABORT,'private'); END`)
	mustOK(t, err)
	opts := BatchOptions{OnSuccess: BatchCallback{Queue: "success"}, OnFinish: BatchCallback{Queue: "finish"}}
	id, err := StartBatch(ctx, records, opts, nil)
	mustOK(t, err)
	b, err := jobadmin.Batch(ctx, records, id)
	if err != nil || b.StartedAt == nil || b.FinishedAt != nil || b.CallbackError != "enqueue failed" || b.Progress() != 0 {
		t.Fatal(b, err)
	}
	checkCounts(t, db, Queue[int]("success"), job.Stats{})
	_, err = db.ExecContext(ctx, "DROP TRIGGER reject_finish; UPDATE grail_jobs_batches SET retry_at=0")
	mustOK(t, err)
	// Both finalizers saw an empty batch. A late addition commits before either writes.
	const q Queue[int] = "late"
	mustOK(t, q.SubmitWith(ctx, records, 1, job.Options{Batch: id}))
	run := func(pool *sql.DB) (bool, error) {
		return sqlite.Transaction(ctx, pool, func(tx *sqlite.Tx) (bool, error) { return finish(ctx, tx, id) })
	}
	if ok, runErr := run(other); ok || runErr != nil {
		t.Fatal(ok, runErr)
	}
	if n, clearReadyErr := q.clearReady(ctx, db); n != 1 || clearReadyErr != nil {
		t.Fatal(n, clearReadyErr)
	}
	results := make(chan bool, 2)
	for _, pool := range []*sql.DB{db, other} {
		_, execErr := pool.ExecContext(ctx, "PRAGMA busy_timeout=5000")
		mustOK(t, execErr)
		go func() {
			ok, opErr := run(pool)
			if opErr != nil {
				t.Error(opErr)
			}
			results <- ok
		}()
	}
	first, second := <-results, <-results
	if first == second {
		t.Fatal("expected one finalizer")
	}
	b, err = jobadmin.Batch(ctx, records, id)
	if err != nil || b.FinishedAt == nil || b.Failed != 0 || b.CallbackError != "" || b.Completed != 1 {
		t.Fatal(b, err)
	}
	for _, q := range []Queue[int]{"success", "finish"} {
		if n, err := q.clearReady(ctx, db); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
}

// Hold the first observer after commit so the second member and maintenance
// can finish before the first progress notification reaches its subscriber.
func TestBatchEvents(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const q Queue[int] = "labels"
	const audit Queue[job.BatchResult] = "audit"
	id, err := StartBatch(ctx, sqlite.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: audit}}, func(tx record.Tx, id job.BatchID) error {
		for i := range 2 {
			if err := q.EnqueueWith(ctx, tx, i, job.Options{Batch: id}); err != nil {
				return err
			}
		}
		return nil
	})
	mustOK(t, err)
	committed := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	var first, second []job.Event
	slow := job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		first = append(first, e)
		if e.Kind == job.Completed {
			close(committed)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	})
	go func() {
		ok, err := q.Handle(func(context.Context, int64, int) error { return nil }).mustPoll(t, db)(slow)
		if !ok && err == nil {
			err = sql.ErrNoRows
		}
		done <- err
	}()
	select {
	case <-committed:
	case err := <-done:
		t.Fatal("missing completion", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	fast := job.WithObserver(ctx, func(_ context.Context, e job.Event) { second = append(second, e) })
	if ok, err := q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }).mustPoll(t, other)(fast); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := (Dispatcher{}).BatchMaintenance(sqlite.Wrap(other))(fast); !ok || err != nil {
		t.Fatal(ok, err)
	}
	close(release)
	mustOK(t, <-done)
	check := func(events []job.Event, completed int64) {
		t.Helper()
		if events[2].Kind != job.Completed || events[2].BatchID != id || events[3].Kind != job.BatchProgress || events[3].Execution != events[2].Execution {
			t.Fatal(events)
		}
		e := events[3]
		if e.BatchID != id || e.TotalJobs != 2 || e.PendingJobs != 2-completed || e.CompletedJobs != completed || e.FailedJobs != 0 || e.Err != nil {
			t.Fatal(e)
		}
	}
	if len(first) != 4 || len(second) != 6 {
		t.Fatal(first, second)
	}
	check(first, 1)
	check(second, 2)
	if e := second[4]; e.Kind != job.FinishBatch || e.BatchID != id || e.CompletedJobs != 2 || e.TotalJobs != 2 {
		t.Fatal(e)
	}
	if e := second[5]; e.Kind != job.SweepStalledBatches || e.Count != 1 || e.Affected != 1 || e.Err != nil {
		t.Fatal(e)
	}
	checkCounts(t, db, audit, job.Stats{Ready: 1})
}

func TestBatchEventRollback(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	var events []job.Event
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) { events = append(events, e) })
	const q Queue[int] = "labels"
	opts := BatchOptions{OnSuccess: BatchCallback{Queue: "success"}, OnFinish: BatchCallback{Queue: "audit"}}
	stop := errors.New("rollback")
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (job.BatchID, error) {
		id, err := StartBatch(ctx, tx, opts, nil)
		if err != nil {
			return 0, err
		}
		return id, stop
	})
	if !errors.Is(err, stop) || len(events) != 0 {
		t.Fatal(err, events)
	}
	id, err := StartBatch(ctx, sqlite.Wrap(db), opts, func(tx record.Tx, id job.BatchID) error {
		return q.EnqueueWith(t.Context(), tx, 1, job.Options{Batch: id})
	})
	mustOK(t, err)
	_, err = db.ExecContext(t.Context(), "PRAGMA foreign_keys=ON; CREATE TABLE parent(id INTEGER PRIMARY KEY); CREATE TABLE child(id REFERENCES parent DEFERRABLE INITIALLY DEFERRED)")
	mustOK(t, err)
	if ok, pollTxErr := q.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
		_, execErr := tx.Exec(ctx, "INSERT INTO child VALUES(1)")
		return execErr
	}).mustPoll(t, db)(ctx); !ok || pollTxErr == nil {
		t.Fatal(ok, pollTxErr)
	}
	if len(events) != 3 || events[2].Kind != job.Interrupted || events[2].Err == nil {
		t.Fatal(events)
	}
	if b, batchStatusErr := jobadmin.Batch(ctx, sqlite.Wrap(other), id); batchStatusErr != nil || b.Pending != 1 || b.Completed != 0 {
		t.Fatal(b, batchStatusErr)
	}
	expire(t, other)
	events = nil
	if ok, pollErr := q.Handle(func(context.Context, int64, int) error { return nil }).mustPoll(t, other)(ctx); !ok || pollErr != nil {
		t.Fatal(ok, pollErr)
	}
	if len(events) != 4 || events[3].Kind != job.BatchProgress || events[3].CompletedJobs != 1 {
		t.Fatal(events)
	}
	_, err = db.ExecContext(t.Context(), "CREATE TRIGGER reject BEFORE INSERT ON grail_jobs_pending WHEN new.queue='audit' BEGIN SELECT RAISE(ABORT,'private'); END")
	mustOK(t, err)
	events = nil
	for i := range 2 {
		if i == 1 {
			// Keep the retry in the future even under a long scheduling pause.
			_, err = db.ExecContext(t.Context(), "UPDATE grail_jobs_batches SET retry_at=9223372036854775807")
			mustOK(t, err)
		}
		if ok, batchMaintenanceErr := (Dispatcher{}).BatchMaintenance(sqlite.Wrap(other))(ctx); ok || batchMaintenanceErr != nil {
			t.Fatal(ok, batchMaintenanceErr)
		}
	}
	if len(events) != 3 || events[0].Kind != job.BatchProgressError || events[0].CallbackError != "enqueue failed" || events[0].Err != nil || events[0].BatchID != id {
		t.Fatal(events)
	}
	for i, e := range events[1:] {
		if e.Kind != job.SweepStalledBatches || e.Count != 1-i || e.Affected != 0 || e.Err != nil {
			t.Fatal(e)
		}
	}
	checkCounts(t, db, Queue[int]("success"), job.Stats{})
	_, err = db.ExecContext(t.Context(), "DROP TRIGGER reject; UPDATE grail_jobs_batches SET retry_at=0")
	mustOK(t, err)
	events = nil
	if n, err := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, sqlite.Wrap(other)); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if len(events) != 2 || events[0].Kind != job.FinishBatch || events[0].BatchID != id || events[1].Affected != 1 {
		t.Fatal(events)
	}
	for _, name := range []Queue[int]{"success", "audit"} {
		checkCounts(t, db, name, job.Stats{Ready: 1})
	}
}

func TestClearBatchesRequiresCutoff(t *testing.T) {
	t.Parallel()
	if _, err := jobadmin.ClearBatches(t.Context(), nil, time.Time{}, 1); err == nil {
		t.Fatal("zero cutoff accepted")
	}
}
