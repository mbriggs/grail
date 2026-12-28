package job

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestBatchIndependentAcknowledgements(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "members"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "finished"}}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueAllWith(ctx, tx, make([]int, 64), Options{Batch: id})
	})
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	var first int64
	check(t, tx.QueryRow(ctx, "DELETE FROM grail_jobs.pending WHERE id=(SELECT min(id) FROM grail_jobs.pending) RETURNING id").Scan(&first))
	check(t, pgx.BeginFunc(ctx, db, func(other pgx.Tx) error {
		if _, execErr := other.Exec(ctx, "SET LOCAL lock_timeout='500ms'"); execErr != nil {
			return execErr
		}
		if _, execErr := other.Exec(ctx, "DELETE FROM grail_jobs.pending WHERE id=$1", first+1); execErr != nil {
			return execErr
		}
		_, opErr := other.Exec(ctx, "UPDATE grail_jobs.pending SET failed_at=now() WHERE id=$1", first+2)
		return opErr
	}))
	pages, err := jobadmin.Batches(ctx, pg.Wrap(db), 0, 1)
	check(t, err)
	if len(pages) != 1 || pages[0].Pending != 62 || pages[0].Failed != 1 || pages[0].Completed != 1 {
		t.Fatal(pages)
	}
	b, err := jobadmin.Batch(ctx, pg.Wrap(tx), id)
	check(t, err)
	if b.Total != 64 || b.Pending != 61 || b.Completed != 2 || b.Failed != 1 {
		t.Fatal(b)
	}
	check(t, tx.Commit(ctx))
	upgradeCycle(t, db, nil)
	var pending, failed int64
	check(t, db.QueryRow(ctx, "SELECT pending,failed FROM grail_jobs.batch_status WHERE id=$1", id).Scan(&pending, &failed))
	if pending != 61 || failed != 1 {
		t.Fatal(pending, failed)
	}
	n, err := q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	b, err = jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if n != 61 || b.Total != 64 || b.Completed != 63 || b.Failed != 1 || b.FinishedAt == nil || b.Failed == 0 {
		t.Fatal(n, b)
	}
	var buckets, callbacks int
	check(t, db.QueryRow(ctx, "SELECT (SELECT count(*) FROM grail_jobs.batch_counts),count(*) FROM grail_jobs.pending WHERE queue='finished'").Scan(&buckets, &callbacks))
	if buckets != 0 || callbacks != 1 {
		t.Fatal(buckets, callbacks)
	}
}

func TestBatchCustomCallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	const q Queue[BatchNotification[[]string]] = "notify"
	args := []string{"original"}
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	cb, err := Callback(q, args, Options{At: at, Priority: -4, Concurrency: Concurrency{Key: "private-account"}})
	check(t, err)
	args[0] = "changed"
	opts := BatchOptions{OnSuccess: cb}
	id, err := StartBatch(ctx, pg.Wrap(db), opts, func(tx record.Tx, id BatchID) error {
		return Queue[int]("member").EnqueueWith(ctx, tx, 1, Options{Batch: id})
	})
	check(t, err)
	refuseUninstall(t, db)
	_, err = Queue[any]("member").clearReady(ctx, pg.Wrap(db))
	check(t, err)
	var valid bool
	check(t, db.QueryRow(ctx, `SELECT p.priority=-4 AND p.available_at=$1 AND p.batch_id IS NULL AND
 p.concurrency_limit=1 AND p.reservation_duration=interval '3 minutes' AND
 b.on_success::text NOT LIKE '%private-account%' FROM grail_jobs.pending p CROSS JOIN grail_jobs.batches b WHERE p.queue='notify'`, at).Scan(&valid))
	if !valid {
		t.Fatal("callback options")
	}
	n, err := jobadmin.ClearBatches(ctx, pg.Wrap(db), at, 1)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	worked, err := pollOne(ctx, db, q.HandleTx(func(_ context.Context, _ record.Tx, _ int64, b BatchNotification[[]string]) error {
		if b.ID != id || b.Completed != 1 || len(b.Arguments) != 1 || b.Arguments[0] != "original" {
			t.Fatal(b)
		}
		return nil
	}))
	check(t, err)
	if !worked {
		t.Fatal("callback not delivered")
	}
	upgradeCycle(t, db, nil)
	_, err = StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "legacy"}}, nil)
	check(t, err)
}

func TestBatchCallbackBusy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	lock, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, lock)
	key := Concurrency{Key: "busy"}
	check(t, Queue[int]("finish").EnqueueWith(ctx, pg.WrapTx(lock), 0, Options{Concurrency: key}))
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnSuccess: BatchCallback{Queue: "success"}, OnFinish: BatchCallback{Queue: "finish", Concurrency: key}}, nil)
	check(t, err)
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.CallbackError != "55P03" || b.StartedAt == nil || b.FinishedAt != nil {
		t.Fatal(b)
	}
	observed, events := captureEvents(t)
	n, err := (Dispatcher{BatchSize: 5}).SweepBatches(observed, pg.Wrap(db))
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
	check(t, lock.Rollback(ctx))
	for _, want := range []int64{1, 0} {
		n, sweepBatchesErr := (Dispatcher{BatchSize: 1}).SweepBatches(observed, pg.Wrap(db))
		check(t, sweepBatchesErr)
		if n != want {
			t.Fatal(n)
		}
	}
	b, err = jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if b.FinishedAt == nil || b.Failed != 0 {
		t.Fatal(b)
	}
	_, err = jobadmin.ClearBatches(observed, pg.Wrap(db), time.Now().Add(time.Hour), 10)
	check(t, err)
	checkKinds(t, *events, SweepStalledBatches, FinishBatch, SweepStalledBatches, SweepStalledBatches, ClearFinishedBatches)
	if e := (*events)[1]; e.BatchID != id || e.TotalJobs != 0 || e.JobID != 0 {
		t.Fatal(e)
	}
	for i, want := range []struct {
		count    int
		affected int64
	}{{1, 0}, {0, 0}, {1, 1}, {0, 0}, {10, 1}} {
		e := (*events)[i]
		if e.Count != want.count || e.Affected != want.affected || e.Err != nil {
			t.Fatal(i, e)
		}
	}
	var names []string
	check(t, db.QueryRow(ctx, "SELECT array_agg(queue ORDER BY id) FROM grail_jobs.pending").Scan(&names))
	if strings.Join(names, ",") != "success,finish" {
		t.Fatal(names)
	}
}

func TestBatchInvalidCallback(t *testing.T) {
	t.Parallel()
	if _, err := Callback(Queue[BatchNotification[int]]("cb"), 1, Options{Batch: 1}); err == nil {
		t.Fatal("nested batch")
	}
	if _, err := Callback(Queue[BatchNotification[chan int]]("cb"), make(chan int), Options{}); err == nil {
		t.Fatal("unsupported arguments")
	}
}

// Mirror Solid Queue's callback failure test. Only the callback insert raises
// deadlock_detected. The member and the next holder must still make progress.
func TestBatchCallbackDeadlockReleasesNextMember(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 3)
	for _, outcome := range []string{"completed", "failed", "deleted"} {
		runCase(outcome, func(t *testing.T) {
			ctx := t.Context()
			db := testdb.Postgres(t, Migrations())
			_, err := db.Exec(ctx, `CREATE FUNCTION reject_callback() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'callback deadlock' USING ERRCODE='40P01'; END $$;
 CREATE TRIGGER reject_callback BEFORE INSERT ON grail_jobs.pending FOR EACH ROW WHEN (NEW.queue='finish') EXECUTE FUNCTION reject_callback()`)
			check(t, err)
			const q Queue[int] = "serial"
			key := Concurrency{Key: "report"}
			id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "finish"}}, func(tx record.Tx, id BatchID) error {
				return q.EnqueueWith(ctx, tx, 1, Options{Batch: id, Concurrency: key})
			})
			check(t, err)
			check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueWith(ctx, pg.WrapTx(tx), 2, Options{Concurrency: key}) }))
			stats, err := q.Stats(ctx, pg.Wrap(db))
			check(t, err)
			if stats.Blocked != 1 {
				t.Fatal(stats)
			}
			if outcome == "deleted" {
				_, err = q.clearReady(ctx, pg.Wrap(db))
				check(t, err)
			} else {
				runner := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "terminal", Attempts: 1, Match: func(error) bool { return true }}}}
				var cause error
				if outcome == "failed" {
					cause = pgx.ErrNoRows
				}
				worked, workOneTxErr := pollOne(ctx, db, runner.HandleTx(func(context.Context, record.Tx, int64, int) error { return cause }))
				if !worked || !errors.Is(workOneTxErr, cause) {
					t.Fatal(worked, workOneTxErr)
				}
			}
			b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
			check(t, err)
			if b.CallbackError != "40P01" || b.Pending != 0 || b.FinishedAt != nil || (b.Failed == 1) != (outcome == "failed") {
				t.Fatal(b)
			}
			stats, err = q.Stats(ctx, pg.Wrap(db))
			check(t, err)
			if stats.Ready != 1 || stats.Blocked != 0 || stats.Claimed != 0 {
				t.Fatal(stats)
			}
			_, err = db.Exec(ctx, "DROP TRIGGER reject_callback ON grail_jobs.pending")
			check(t, err)
			for _, want := range []int64{1, 0} {
				n, sweepBatchesErr := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, pg.Wrap(db))
				check(t, sweepBatchesErr)
				if n != want {
					t.Fatalf("recovered %d batches, want %d", n, want)
				}
			}
			callbacks, err := db.Query(ctx, "SELECT payload FROM grail_jobs.pending WHERE queue='finish'")
			check(t, err)
			result, err := pgx.CollectExactlyOneRow(callbacks, pgx.RowTo[BatchResult])
			check(t, err)
			if result.ID != id || result.Total != 1 || result.Failed != b.Failed || result.Completed != b.Completed {
				t.Fatal("recovery changed the original outcome", result, b)
			}
		})
	}
}

func TestBatchCallbackAdmission(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	const q Queue[BatchResult] = "limited"
	cb := BatchCallback{Queue: q, Concurrency: Concurrency{Key: "shared"}}
	var ids []BatchID
	for i := range 3 {
		cb.Concurrency.OnConflict = discardIf(i == 2)
		id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: cb}, nil)
		check(t, err)
		b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
		check(t, err)
		if b.FinishedAt == nil || b.Failed != 0 {
			t.Fatal(b)
		}
		ids = append(ids, id)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 || stats.Blocked != 1 {
		t.Fatal(stats)
	}
	for i := range 3 {
		worked, err := pollOne(ctx, db, q.HandleTx(func(_ context.Context, _ record.Tx, _ int64, b BatchResult) error {
			if b.ID != ids[i] {
				t.Fatal(b)
			}
			return nil
		}))
		check(t, err)
		if worked != (i < 2) {
			t.Fatal(i, worked)
		}
	}
}

func TestMemberEvents(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "events"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueAllWith(ctx, tx, []int{1, 2}, Options{Batch: id})
	})
	check(t, err)
	cause := errors.New("lost")
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "retry", Match: func(error) bool { return true }, Attempts: 2, Wait: Fixed(0, 0)}}}
	for range 2 {
		_, err = pollOne(ctx, db, r.HandleTx(func(context.Context, record.Tx, int64, int) error { return cause }))
		if !errors.Is(err, cause) {
			t.Fatal(err)
		}
	}
	_, err = pollOne(ctx, db, q.Handle(func(context.Context, int64, int) error { return nil }))
	check(t, err)
	checkKinds(t, *events, EnqueueAll, Claim, Started, RetryScheduled, Claim, Started, Failed, BatchProgress, Claim, Started, Completed, FinishBatch)
	for _, i := range []int{0, 6, 7, 10, 11} {
		if e := (*events)[i]; e.BatchID != id || e.InTransaction != (i == 0) {
			t.Fatal(i, e)
		}
	}
	for i, n := range map[int]int64{7: 0, 11: 1} {
		e := (*events)[i]
		if e.Execution != (*events)[i-1].Execution || e.JobID == 0 || e.CompletedJobs != n || e.PendingJobs != 1-n || e.FailedJobs != 1 || e.TotalJobs != 2 {
			t.Fatal(e)
		}
	}
}

func TestMemberCallbackEvents(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "member"
	_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT no_finish CHECK (queue <> 'finish')")
	check(t, err)
	opts := BatchOptions{OnFinish: BatchCallback{Queue: "finish"}}
	id, err := StartBatch(ctx, pg.Wrap(db), opts, func(tx record.Tx, id BatchID) error { return q.EnqueueWith(ctx, tx, 1, Options{Batch: id}) })
	check(t, err)
	_, err = pollOne(ctx, db, q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }))
	check(t, err)
	checkKinds(t, *events, Enqueue, Claim, Started, Completed, BatchProgressError)
	if e := (*events)[4]; e.CallbackError != "23514" || e.BatchID != id || e.CompletedJobs != 1 || e.JobID != (*events)[3].JobID || e.Err != nil {
		t.Fatal(e)
	}
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT no_finish")
	check(t, err)
	*events = nil
	n, err := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, pg.Wrap(db))
	check(t, err)
	checkKinds(t, *events, FinishBatch, SweepStalledBatches)
	if e := (*events)[0]; n != 1 || e.BatchID != id || e.JobID != 0 || e.CompletedJobs != 1 {
		t.Fatal(n, e)
	}
	*events = nil
	empty, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{}, nil)
	check(t, err)
	checkKinds(t, *events, FinishBatch)
	if e := (*events)[0]; e.BatchID != empty || e.TotalJobs != 0 {
		t.Fatal(e)
	}
}

func TestProgressReadFailureDoesNotUndoWork(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "member"
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error { return q.EnqueueWith(ctx, tx, 1, Options{Batch: id}) })
	check(t, err)
	_, err = db.Exec(ctx, "ALTER VIEW grail_jobs.batch_status RENAME TO unavailable")
	check(t, err)
	_, err = pollOne(ctx, db, q.Handle(func(context.Context, int64, int) error { return nil }))
	check(t, err)
	checkKinds(t, *events, Enqueue, Claim, Started, Completed, BatchProgressError)
	if e := (*events)[4]; e.BatchID != id || e.Err == nil {
		t.Fatal(e)
	}
	var finished bool
	check(t, db.QueryRow(ctx, "SELECT finished_at IS NOT NULL FROM grail_jobs.batches WHERE id=$1", id).Scan(&finished))
	if !finished {
		t.Fatal("acknowledgement rolled back")
	}
}

func TestObservedWorkersAcrossUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "legacy"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, pg.WrapTx(tx), []int{1, 2}) }))
	handle := func(context.Context, record.Tx, int64, int) error { return nil }
	_, err := pollOne(ctx, db, q.HandleTx(handle))
	check(t, err)
	poll, err := Select(pg.Wrap(db), []string{"legacy"}, Runner[int]{Queue: q}.HandleTx(handle))
	check(t, err)
	_, err = poll(ctx)
	check(t, err)
	checkKinds(t, *events, EnqueueAll, Claim, Started, Completed, Claim, Started, Completed)
	upgradeCycle(t, db, nil)
	*events = nil
	_, err = StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error { return q.EnqueueWith(ctx, tx, 3, Options{Batch: id}) })
	check(t, err)
	_, err = poll(ctx)
	check(t, err)
	checkKinds(t, *events, Enqueue, Claim, Started, Completed, FinishBatch)
}

// Solid Queue's batch_test.rb exercises an aborting before_enqueue. Grail's
// callback inserts run in PostgreSQL, including during maintenance recovery.
func TestBatchCallbackEnqueueTrigger(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `
 CREATE TABLE callback_audit(batch_id bigint PRIMARY KEY);
 CREATE FUNCTION filter_report() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
   INSERT INTO callback_audit VALUES ((NEW.payload->>'ID')::bigint);
   IF NEW.payload->'Metadata'->>'quiet' = 'true' THEN RETURN NULL; END IF;
   RETURN NEW;
 END $$;
 CREATE TRIGGER filter_report BEFORE INSERT ON grail_jobs.pending
 FOR EACH ROW WHEN (NEW.queue='report.success') EXECUTE FUNCTION filter_report();
 ALTER TABLE grail_jobs.pending ADD CONSTRAINT reject_finish CHECK (queue <> 'report.finish')`)
	check(t, err)
	opts := BatchOptions{OnSuccess: BatchCallback{Queue: "report.success", Concurrency: Concurrency{Key: "recipient"}}, OnFinish: BatchCallback{Queue: "report.finish"}, Metadata: map[string]bool{"quiet": true}}
	id, err := StartBatch(ctx, pg.Wrap(db), opts, nil)
	check(t, err)
	var count int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM callback_audit").Scan(&count))
	if count != 0 {
		t.Fatal("audit escaped callback rollback")
	}
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT reject_finish")
	check(t, err)
	n, err := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, pg.Wrap(db))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	var audited BatchID
	check(t, db.QueryRow(ctx, "SELECT batch_id FROM callback_audit").Scan(&audited))
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if audited != id || b.FinishedAt == nil || b.Failed != 0 {
		t.Fatal(audited, b)
	}
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.key_limits").Scan(&count))
	if count != 0 {
		t.Fatal("suppressed callback retained its key")
	}
	opts.Metadata = nil
	other, err := StartBatch(ctx, pg.Wrap(db), opts, nil)
	check(t, err)
	var ids []int64
	check(t, db.QueryRow(ctx, "SELECT array_agg((payload->>'ID')::bigint ORDER BY id) FROM grail_jobs.pending WHERE queue='report.success'").Scan(&ids))
	if len(ids) != 1 || BatchID(ids[0]) != other {
		t.Fatal(ids)
	}
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue='report.finish'").Scan(&count))
	if count != 2 {
		t.Fatal(count)
	}
	// A later suppressed insert shares the visible key with a queued callback.
	opts.Metadata = map[string]bool{"quiet": true}
	_, err = StartBatch(ctx, pg.Wrap(db), opts, nil)
	check(t, err)
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.key_limits").Scan(&count))
	if count != 1 {
		t.Fatal("suppressed callback removed an occupied key")
	}
}
