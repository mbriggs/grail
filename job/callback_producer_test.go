//go:build !grail_sqlite

package job

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestCallbackProducerPair(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	db := testdb.Postgres(t, Migrations())
	const q Queue[BatchNotification[string]] = "finish"
	cb, err := Callback(q, "original", Options{Concurrency: Concurrency{Key: "account"}})
	check(t, err)
	cb.RequireProducer = true
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: cb, OnSuccess: BatchCallback{Queue: "success"}}, nil)
	check(t, err)
	checkKinds(t, *events, BatchProgress)
	status, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if status.FinishedAt != nil || status.CallbackError != "" || !status.AwaitingProducer {
		t.Fatal(status)
	}
	n, err := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, pg.Wrap(db))
	check(t, err)
	if n != 0 || (*events)[1].Count != 0 {
		t.Fatal(n, *events)
	}
	_, err = db.Exec(ctx, "CREATE TABLE audit(id bigint)")
	check(t, err)
	fail := true
	commits := 0
	cause := errors.New("after enqueue")
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	p := Producer[BatchNotification[string]]{Queue: q, AroundEnqueue: func(ctx context.Context, tx pgx.Tx, e *Entry[BatchNotification[string]], next Next) error {
		if e.Value.ID != id || e.Value.Arguments != "original" || e.Value.FinishedAt.IsZero() {
			t.Fatal(e)
		}
		check(t, pg.AfterCommit(tx, func() { commits++ }))
		_, execErr := tx.Exec(ctx, "INSERT INTO audit VALUES($1)", e.Value.ID)
		if execErr != nil {
			return execErr
		}
		e.Value.Arguments = "updated"
		e.Value.ID = 999
		e.Options.Priority = -3
		e.Options.At = at
		if nextErr := next(ctx); nextErr != nil {
			return nextErr
		}
		if fail {
			return cause
		}
		return nil
	}}
	poll := mustBatchCallbacks(t, db, ForCallbacks(p))
	worked, err := poll(ctx)
	if !worked || !errors.Is(err, cause) || commits != 0 {
		t.Fatal(worked, err, commits)
	}
	checkKinds(t, *events, BatchProgress, SweepStalledBatches, BatchProgressError)
	if e := (*events)[2]; e.CallbackError != "GB002" || e.BatchID != id {
		t.Fatal(e)
	}
	var count int
	check(t, db.QueryRow(ctx, "SELECT (SELECT count(*) FROM grail_jobs.pending)+(SELECT count(*) FROM audit)").Scan(&count))
	if count != 0 {
		t.Fatal(count)
	}
	if worked, err = poll(ctx); worked || err != nil {
		t.Fatal(worked, err)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.batches SET callback_attempt=now()-interval '2 minutes'")
	check(t, err)
	fail = false
	worked, err = poll(ctx)
	check(t, err)
	if !worked || commits != 1 {
		t.Fatal(worked, commits)
	}
	checkKinds(t, *events, BatchProgress, SweepStalledBatches, BatchProgressError, FinishBatch)
	var result BatchNotification[string]
	check(t, db.QueryRow(ctx, `SELECT payload FROM grail_jobs.pending WHERE queue='finish' AND priority=-3 AND available_at=$1 AND concurrency_key=$2 AND batch_id IS NULL`, at, cb.Concurrency.digest("finish")).Scan(&result))
	if result.ID != id || result.Arguments != "updated" {
		t.Fatal(result)
	}
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue='success'").Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
}

func TestCallbackProducerVeto(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(ctx, "CREATE TABLE audit(id bigint)")
	check(t, err)
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnSuccess: BatchCallback{Queue: "maybe", RequireProducer: true}, OnFinish: BatchCallback{Queue: "always"}}, func(tx record.Tx, id BatchID) error {
		return Queue[int]("members").EnqueueWith(ctx, tx, 1, Options{Batch: id})
	})
	check(t, err)
	n, err := Queue[any]("members").clearReady(ctx, db)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	poll := mustBatchCallbacks(t, db, ForCallbacks(Producer[BatchResult]{Queue: "maybe", AroundEnqueue: func(ctx context.Context, tx pgx.Tx, e *Entry[BatchResult], next Next) error {
		if e.Value.ID != id || e.Value.Completed != 1 {
			t.Fatal(e)
		}
		_, execErr := tx.Exec(ctx, "INSERT INTO audit VALUES($1)", id)
		return execErr
	}}))
	worked, err := poll(ctx)
	check(t, err)
	if !worked {
		t.Fatal("missed batch")
	}
	var ok bool
	check(t, db.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM audit) AND array_agg(queue)=ARRAY['always'] FROM grail_jobs.pending`).Scan(&ok))
	if !ok {
		t.Fatal("veto did not isolate writes")
	}
}

func TestCallbackProducerConcurrency(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "finish", RequireProducer: true}}, nil)
	check(t, err)
	var calls atomic.Int32
	poll := mustBatchCallbacks(t, db, ForCallbacks(Producer[BatchResult]{Queue: "finish", AroundEnqueue: func(ctx context.Context, _ pgx.Tx, _ *Entry[BatchResult], next Next) error {
		calls.Add(1)
		return next(ctx)
	}}))
	var group sync.WaitGroup
	var worked atomic.Int32
	for range 8 {
		group.Go(func() {
			ok, err := poll(ctx)
			if err != nil {
				t.Error(err)
			}
			if ok {
				worked.Add(1)
			}
		})
	}
	group.Wait()
	if calls.Load() != 1 || worked.Load() != 1 {
		t.Fatal(calls.Load(), worked.Load())
	}
}

func TestCallbackProducerUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	opts := BatchOptions{OnFinish: BatchCallback{Queue: "finish", RequireProducer: true}}
	_, err := StartBatch(ctx, pg.Wrap(db), opts, nil)
	check(t, err)
	refuseUninstall(t, db)
	if worked, batchCallbacksErr := mustBatchCallbacks(t, db)(ctx); !worked || batchCallbacksErr == nil {
		t.Fatal(worked, batchCallbacksErr)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.batches SET callback_attempt=NULL")
	check(t, err)
	_, err = mustBatchCallbacks(t, db, ForCallbacks(Producer[BatchResult]{Queue: "finish"}))(ctx)
	check(t, err)
	upgradeCycle(t, db, nil)
}

func TestCallbackProducerRollbackAndPanic(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	db := testdb.Postgres(t, Migrations())
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "finish", RequireProducer: true}}, nil)
	check(t, err)
	panicNow := false
	p := ForCallbacks(Producer[BatchResult]{Queue: "finish", AroundEnqueue: func(ctx context.Context, _ pgx.Tx, _ *Entry[BatchResult], next Next) error {
		if nextErr := next(ctx); nextErr != nil {
			return nextErr
		}
		if panicNow {
			panic("application data")
		}
		return nil
	}})
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	worked, err := mustBatchCallbacks(t, tx, p)(ctx)
	check(t, err)
	if !worked {
		t.Fatal("not claimed")
	}
	checkKinds(t, *events, BatchProgress, FinishBatch)
	if !(*events)[1].InTransaction {
		t.Fatal(*events)
	}
	poll := mustBatchCallbacks(t, db, p)
	if worked, err = poll(ctx); err != nil || worked {
		t.Fatal(worked, err)
	}
	check(t, tx.Rollback(ctx))
	panicNow = true
	if worked, err = poll(ctx); err == nil || !worked {
		t.Fatal(worked, err)
	}
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if !b.AwaitingProducer || b.FinishedAt != nil || b.CallbackError != "GB002" {
		t.Fatal(b)
	}
	checkKinds(t, *events, BatchProgress, FinishBatch, BatchProgressError)
	var count int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending").Scan(&count))
	if count != 0 {
		t.Fatal(count)
	}
}

func TestCallbackProducerAdmission(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	key := Concurrency{Key: "new-key"}
	lock, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, lock)
	check(t, Queue[int]("finish").EnqueueWith(ctx, pg.WrapTx(lock), 0, Options{Concurrency: key}))
	cb, err := Callback(Queue[BatchNotification[*int]]("finish"), (*int)(nil), Options{})
	check(t, err)
	cb.RequireProducer = true
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: cb}, nil)
	check(t, err)
	poll := mustBatchCallbacks(t, db, ForCallbacks(Producer[BatchNotification[*int]]{Queue: "finish", AroundEnqueue: func(ctx context.Context, _ pgx.Tx, entry *Entry[BatchNotification[*int]], next Next) error {
		if entry.Value.Arguments != nil {
			t.Fatal(entry)
		}
		entry.Options.Concurrency = key
		return next(ctx)
	}}))
	worked, err := poll(ctx)
	if !worked || err == nil {
		t.Fatal(worked, err)
	}
	b, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if !b.AwaitingProducer || b.CallbackError != "55P03" {
		t.Fatal(b)
	}
	check(t, lock.Rollback(ctx))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.batches SET callback_attempt=NULL")
	check(t, err)
	worked, err = poll(ctx)
	check(t, err)
	if !worked {
		t.Fatal("missed retry")
	}
	var ok bool
	check(t, db.QueryRow(ctx, "SELECT payload->'Arguments'='null'::jsonb AND concurrency_key=$1 FROM grail_jobs.pending", key.digest("finish")).Scan(&ok))
	if !ok {
		t.Fatal("lost null arguments or key")
	}
}

// A second session commits after the poller's repeatable-read snapshot.
// PostgreSQL must reject the stale update even though the callback insert
// itself succeeded. Retrying the whole poll needs a fresh snapshot.
func TestCallbackSerialization(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(ctx, "CREATE TABLE totals(n int); INSERT INTO totals VALUES(0)")
	check(t, err)
	id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnSuccess: BatchCallback{Queue: "success"}, OnFinish: BatchCallback{Queue: "finish", RequireProducer: true}}, nil)
	check(t, err)
	conn, err := db.Acquire(ctx)
	check(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, "SET default_transaction_isolation='repeatable read'")
	check(t, err)
	conflict := true
	p := Producer[BatchResult]{Queue: "finish", AroundEnqueue: func(ctx context.Context, tx pgx.Tx, _ *Entry[BatchResult], next Next) error {
		if nextErr := next(ctx); nextErr != nil {
			return nextErr
		}
		if conflict {
			if _, execErr := db.Exec(ctx, "UPDATE totals SET n=n+1"); execErr != nil {
				return execErr
			}
		}
		_, opErr := tx.Exec(ctx, "UPDATE totals SET n=n+1")
		return opErr
	}}
	poll := mustBatchCallbacks(t, conn, ForCallbacks(p))
	worked, err := poll(ctx)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "40001" {
		t.Fatalf("expected serialization failure, got %v", err)
	}
	status, err := jobadmin.Batch(ctx, pg.Wrap(db), id)
	check(t, err)
	if worked || status.CallbackError != "" || status.FinishedAt != nil || !status.AwaitingProducer {
		t.Fatalf("serialization consumed callback attempt: worked=%v status=%+v", worked, status)
	}
	checkKinds(t, *events, BatchProgress)
	conflict = false
	worked, err = poll(ctx)
	check(t, err)
	if !worked {
		t.Fatal("retry delayed after serialization failure")
	}
	checkKinds(t, *events, BatchProgress, FinishBatch)
	var n, success, finish int
	check(t, db.QueryRow(ctx, "SELECT (SELECT n FROM totals),count(*) FILTER (WHERE queue='success'),count(*) FILTER (WHERE queue='finish') FROM grail_jobs.pending").Scan(&n, &success, &finish))
	if n != 2 || success != 1 || finish != 1 {
		t.Fatalf("total=%d success=%d finish=%d", n, success, finish)
	}
}

func mustBatchCallbacks(t testing.TB, db pg.DB, producers ...CallbackProducer) Poll {
	t.Helper()
	poll, err := BatchCallbacks(db, producers...)
	if err != nil {
		t.Fatal(err)
	}
	return poll
}
