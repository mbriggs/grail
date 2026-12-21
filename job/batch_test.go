package job

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestBatchLifecycle(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "batch"
	opts := BatchOptions{Description: "daily", Metadata: map[string]int{"report": 42},
		OnSuccess: BatchCallback{Queue: "success"}, OnFailure: BatchCallback{Queue: "failure"},
		OnFinish: BatchCallback{Queue: "finish", Priority: -2}}
	id, err := StartBatch(ctx, pg.Wrap(db), opts, func(tx record.Tx, id BatchID) error {
		return q.EnqueueBatch(ctx, tx, []Entry[int]{{1, Options{Batch: id}}, {2, Options{Batch: id}}, {3, Options{}}})
	})
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueWith(ctx, pg.WrapTx(tx), 4, Options{Batch: id}) }))
	status := func(pending int64, progress float64) {
		t.Helper()
		b, statusErr := jobadmin.Batch(ctx, pg.Wrap(db), id)
		check(t, statusErr)
		if b.Pending != pending || b.Total != 3 || b.Completed != 3-pending || b.Progress() != progress || b.Failed != 0 || (b.FinishedAt == nil) != (pending != 0) {
			t.Fatal(b)
		}
	}
	status(3, 0)
	worked, err := pollOne(ctx, db, q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }))
	check(t, err)
	if !worked {
		t.Fatal("missing job")
	}
	status(2, 33.33)
	n, err := q.ClearReadyInBatches(ctx, pg.Wrap(db), 2)
	check(t, err)
	if n != 3 {
		t.Fatal(n)
	}
	status(0, 100)
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueWith(ctx, pg.WrapTx(tx), 5, Options{Batch: id}) })
	if !errors.Is(err, ErrBatchFinished) {
		t.Fatal(err)
	}
	n, err = jobadmin.ClearBatches(ctx, pg.Wrap(db), time.Now().Add(time.Hour), 1)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	for _, cb := range []Queue[BatchResult]{"success", "finish", "failure"} {
		worked, err := pollOne(ctx, db, cb.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, b BatchResult) error {
			if b.ID != id || b.Total != 3 || b.Completed != 3 || b.Failed != 0 || b.Description != "daily" || string(b.Metadata) != "{\"report\": 42}" || b.FinishedAt.IsZero() {
				t.Fatal(b, string(b.Metadata))
			}
			return nil
		}))
		check(t, err)
		if worked != (cb != "failure") {
			t.Fatal(cb, worked)
		}
	}
}

func TestBatchFailedAndManualRetry(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "failed"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFailure: BatchCallback{Queue: "failure"}, OnFinish: BatchCallback{Queue: "finish"}}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueAllWith(ctx, tx, []int{1, 2}, Options{Batch: id})
	})
	check(t, err)
	cause := errors.New("lost")
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "retry", Match: func(err error) bool { return true }, Attempts: 2, Wait: Fixed(0, 0)}}}
	for i := range 2 {
		worked, workOneTxErr := pollOne(ctx, db, r.HandleTx(func(context.Context, record.Tx, int64, int) error { return cause }))
		if !worked || !errors.Is(workOneTxErr, cause) {
			t.Fatal(worked, workOneTxErr)
		}
		b, workOneTxErr := jobadmin.Batch(ctx, pg.Wrap(db), id)
		check(t, workOneTxErr)
		if b.Total != 2 || b.Failed != int64(i) || b.Pending != int64(2-i) || b.Completed != 0 || b.FinishedAt != nil {
			t.Fatal(b)
		}
	}
	_, err = q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	failures, err := q.Failures(ctx, pg.Wrap(db), 0, 1)
	check(t, err)
	if len(failures) != 1 {
		t.Fatal(failures)
	}
	n, err := q.Retry(ctx, pg.Wrap(db), failures[0].ID)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	_, err = q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	n, err = jobadmin.ClearBatches(ctx, pg.Wrap(db), time.Now().Add(time.Hour), 5)
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.Total != 2 || b.Failed != 1 || b.Completed != 1 || b.Pending != 0 || b.FinishedAt == nil {
		t.Fatal(b)
	}
	for _, cb := range []Queue[any]{"failure", "finish"} {
		stats, err := cb.Stats(ctx, pg.Wrap(db))
		check(t, err)
		if stats.Ready != 1 {
			t.Fatal(cb, stats)
		}
	}
}

func TestBatchRollbackAndSweep(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	opts := BatchOptions{OnSuccess: BatchCallback{Queue: "success"}, OnFinish: BatchCallback{Queue: "finish"}}
	rollback := errors.New("rollback")
	_, err := StartBatch(ctx, pg.Wrap(db), opts, func(tx record.Tx, id BatchID) error {
		check(t, Queue[int]("test").EnqueueWith(ctx, tx, 1, Options{Batch: id}))
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT no_finish CHECK (queue <> 'finish')")
	check(t, err)
	id, err := StartBatch(ctx, pg.Wrap(db), opts, nil)
	check(t, err)
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.CallbackError != "23514" || b.FinishedAt != nil || b.Progress() != 0 {
		t.Fatal(b)
	}
	var count int
	check(t, db.QueryRow(ctx, "select count(*) from grail_jobs.pending").Scan(&count))
	if count != 0 {
		t.Fatal(count)
	}
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT no_finish")
	check(t, err)
	for _, want := range []int64{1, 0} {
		n, sweepBatchesErr := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, pg.Wrap(db))
		check(t, sweepBatchesErr)
		if n != want {
			t.Fatal(n, want)
		}
	}
	b, err = jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.CallbackError != "" || b.FinishedAt == nil {
		t.Fatal(b)
	}
	check(t, db.QueryRow(ctx, "select count(*) from grail_jobs.pending").Scan(&count))
	if count != 2 {
		t.Fatal(count)
	}
}

func TestBatchConcurrentWriters(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const q Queue[int] = "members"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "done"}}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueWith(ctx, tx, 0, Options{Batch: id})
	})
	check(t, err)
	results := make(chan error, 8)
	for i := range 8 {
		go func() {
			results <- pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{i, i, i}, Options{Batch: id}) })
		}()
	}
	for range 8 {
		check(t, <-results)
	}
	var updates, finishes atomic.Int32
	ctx = WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind == BatchProgress {
			updates.Add(1)
		} else if e.Kind == FinishBatch {
			finishes.Add(1)
			if e.BatchID != id || e.CompletedJobs != 25 || e.PendingJobs != 0 {
				t.Errorf("unexpected finish %+v", e)
			}
		}
	})
	for range 8 {
		go func() {
			for {
				worked, workOneTxErr := pollOne(ctx, db, q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }))
				if workOneTxErr != nil || !worked {
					results <- workOneTxErr
					return
				}
			}
		}()
	}
	for range 8 {
		check(t, <-results)
	}
	if updates.Load() != 24 || finishes.Load() != 1 {
		t.Fatalf("updates %d, finishes %d", updates.Load(), finishes.Load())
	}
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.Total != 25 || b.Completed != 25 || b.FinishedAt == nil {
		t.Fatal(b)
	}
	stats, err := Queue[any]("done").Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 {
		t.Fatal(stats)
	}
}

func TestBatchAdmissionDiscards(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "admission"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error {
		opts := Options{Batch: id, Concurrency: Concurrency{Key: "user", DiscardOnConflict: true}}
		if err := q.EnqueueAllWith(ctx, tx, []int{1, 2, 3}, opts); err != nil {
			return err
		}
		return q.EnqueueWith(ctx, tx, 4, opts)
	})
	check(t, err)
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.Total != 4 || b.Pending != 1 || b.Completed != 3 {
		t.Fatal(b)
	}
	_, err = q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	b, err = jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.FinishedAt == nil || b.Completed != 4 {
		t.Fatal(b)
	}
}

// A worker shares delivery and maintenance polls in Stockroom. Even when
// an entire page fails, the next rotation must reach the healthy batch.
func TestBatchMaintenanceRotates(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT reject_broken CHECK (queue <> 'broken')")
	check(t, err)
	_, err = db.Exec(ctx, `INSERT INTO grail_jobs.batches(description,metadata,started_at,on_finish)
 SELECT 'stalled','{}',now()-interval '1 day',
 jsonb_build_object('Queue', CASE WHEN n <= $1 THEN 'broken' ELSE 'finish' END,'Priority',0,'Discard',false)
 FROM generate_series(1,$1::integer+1) n ORDER BY n`, DefaultBatchSize)
	check(t, err)
	var events []int
	ctx = WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind == SweepStalledBatches {
			events = append(events, e.Count)
		}
	})
	poll := (Dispatcher{}).BatchMaintenance(pg.Wrap(db))
	delivery := func(ctx context.Context) (bool, error) {
		events = append(events, 0)
		if len(events) == 2 {
			// A batch that stalls after the first page belongs to a later
			// cycle. Continuing with a fresh cutoff would also retry failures.
			_, err := db.Exec(ctx, `INSERT INTO grail_jobs.batches(description,metadata,started_at,on_finish)
 SELECT 'late','{}',clock_timestamp(),on_finish FROM grail_jobs.batches ORDER BY id DESC LIMIT 1`)
			return false, err
		}
		if len(events) > 6 {
			return false, errors.New("retried failed batches in the same pass")
		}
		return false, nil
	}
	check(t, Worker{Queues: []Poll{poll, delivery}}.Drain(ctx))
	if !slices.Equal(events, []int{DefaultBatchSize, 0, 1, 0}) {
		t.Fatalf("page sizes interleaved with delivery polls: %v", events)
	}
	var failed, ready int
	check(t, db.QueryRow(ctx, `SELECT (SELECT count(*) FROM grail_jobs.batches WHERE callback_error='23514'),
 (SELECT count(*) FROM grail_jobs.pending WHERE queue='finish')`).Scan(&failed, &ready))
	if failed != DefaultBatchSize || ready != 1 {
		t.Fatalf("failed=%d ready=%d", failed, ready)
	}
	// A new poller has its own timer and sees the later batch.
	check(t, Worker{Queues: []Poll{(Dispatcher{}).BatchMaintenance(pg.Wrap(db))}}.Drain(ctx))
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue='finish'").Scan(&ready))
	if ready != 2 {
		t.Fatalf("next sweep: %d ready", ready)
	}
}

func TestBatchMaintenanceAfterAcknowledgement(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT no_finish CHECK (queue <> 'finish')")
	check(t, err)
	const q Queue[int] = "work"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "finish"}}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueWith(ctx, tx, 1, Options{Batch: id})
	})
	check(t, err)
	worked, err := pollOne(ctx, db, q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }))
	check(t, err)
	if !worked {
		t.Fatal("missing member")
	}
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.Completed != 1 || b.CallbackError != "23514" || b.FinishedAt != nil {
		t.Fatal(b)
	}
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT no_finish")
	check(t, err)
	check(t, Worker{Queues: []Poll{(Dispatcher{}).BatchMaintenance(pg.Wrap(db))}}.Drain(ctx))
	b, err = jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.Completed != 1 || b.FinishedAt == nil || b.CallbackError != "" {
		t.Fatal(b)
	}
	stats, err := Queue[any]("finish").Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 {
		t.Fatal(stats)
	}
}

// Keep the add uncommitted until the worker has selected the previous last
// job. Its original statement snapshot cannot see the new member.
func TestBatchFinalClaimRacesAddition(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "race"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnSuccess: BatchCallback{Queue: "success"}}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueWith(ctx, tx, 1, Options{Batch: id})
	})
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 2, Options{Batch: id}))
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, workOneTxErr := pollOne(ctx, db, q.HandleTx(func(context.Context, record.Tx, int64, int) error {
			close(started)
			return nil
		}))
		done <- workOneTxErr
	}()
	select {
	case <-started:
	case doneErr := <-done:
		t.Fatal("worker failed to claim first member", doneErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check(t, tx.Commit(ctx))
	check(t, <-done)
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.Pending != 1 || b.Completed != 1 || b.FinishedAt != nil {
		t.Fatal(b)
	}
	stats, err := Queue[any]("success").Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 0 {
		t.Fatal(stats)
	}
	_, err = q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	stats, err = Queue[any]("success").Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 {
		t.Fatal(stats)
	}
}

// encoding/json replaces malformed UTF-8 with U+FFFD. A damaged queue
// name must never deliver the callback to a different, valid queue.
func TestBatchSerialization(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	for _, opts := range []BatchOptions{
		{Metadata: map[string]int{"bad\x00key": 1}},
		{Metadata: make(chan int)},
		{Description: "bad\x00description"},
		{OnSuccess: BatchCallback{Queue: "done\xff"}},
		{OnFinish: BatchCallback{Queue: "done\x00"}},
		{OnFailure: BatchCallback{Queue: "done\xfe"}},
	} {
		id, err := StartBatch(ctx, pg.Wrap(db), opts, func(record.Tx, BatchID) error {
			t.Error("ran batch body with invalid options")
			return nil
		})
		if id != 0 || !errors.Is(err, ErrSerialization) {
			t.Errorf("id %d, error %v", id, err)
		}
	}
	for _, q := range []Queue[BatchNotification[int]]{"done\xff", "done\x00"} {
		if _, err := Callback(q, 1, Options{}); !errors.Is(err, ErrSerialization) {
			t.Errorf("callback %q: %v", q, err)
		}
	}
	const done Queue[BatchResult] = "done\ufffd"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: done}}, nil)
	check(t, err)
	worked, err := pollOne(ctx, db, done.HandleTx(func(_ context.Context, _ record.Tx, _ int64, b BatchResult) error {
		if b.ID != id {
			t.Errorf("received batch %d, want %d", b.ID, id)
		}
		return nil
	}))
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestBatchMemberSerialization(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[string] = "names"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error {
		opts := Options{Batch: id}
		if err := q.EnqueueWith(ctx, tx, "bad\x00name", opts); !errors.Is(err, ErrSerialization) {
			t.Errorf("encoding: %v", err)
		}
		return q.EnqueueWith(ctx, tx, "tea", opts)
	})
	check(t, err)
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.Pending != 1 || b.Total != 1 {
		t.Fatal(b)
	}
	worked, err := pollOne(ctx, db, q.HandleTx(func(_ context.Context, _ record.Tx, _ int64, name string) error {
		if name != "tea" {
			t.Errorf("delivered %q", name)
		}
		return nil
	}))
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
	b, err = jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.Completed != 1 || b.Total != 1 || b.FinishedAt == nil {
		t.Fatal(b)
	}
}
