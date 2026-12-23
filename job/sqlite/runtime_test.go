package sqlitejob

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestRuntimeDrain(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool, _ := openQueue(t)
	db := sqlite.Wrap(pool)
	const input Queue[int] = "labels"
	const output Queue[int] = "print"
	var printed []int
	printer := Runner[int]{Queue: output, Resolve: func(_ context.Context, tx record.Tx, _ *int) error {
		if tx != nil {
			t.Error("external handler resolved in a transaction")
		}
		return nil
	}}
	runtime := Runtime{Handlers: []Handler{
		input.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, n int) error {
			return output.Enqueue(ctx, tx, n)
		}),
		printer.Handle(func(_ context.Context, _ int64, n int) error {
			printed = append(printed, n)
			return nil
		}),
	}}
	mustOK(t, input.Submit(ctx, db, 42))
	mustOK(t, runtime.Check(db))
	if len(printed) != 0 {
		t.Fatal("Check performed work")
	}
	mustOK(t, runtime.Drain(ctx, db))
	if !slices.Equal(printed, []int{42}) {
		t.Fatalf("printed %v", printed)
	}
}

func TestSQLiteConsumerDialect(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const q Queue[int] = "labels"
	db := foreignTransaction{}
	_, statsErr := q.Stats(ctx, db)
	_, failuresErr := q.Failures(ctx, db, 0, 1)
	_, tickErr := (Scheduler{}).Tick(ctx, db)
	_, pollErr := q.Handle(func(context.Context, int64, int) error { return nil }).Poll(db)
	for _, err := range []error{q.Pause(ctx, db), statsErr, failuresErr, tickErr, pollErr} {
		if !errors.Is(err, record.ErrDialectMismatch) {
			t.Fatalf("expected dialect mismatch, got %v", err)
		}
	}
}

func TestRuntimeDrainPastFailedBatch(t *testing.T) {
	t.Parallel()
	pool, _ := openQueue(t)
	db := sqlite.Wrap(pool)
	ctx := t.Context()
	_, err := db.Exec(ctx, `CREATE TRIGGER reject_broken BEFORE INSERT ON grail_jobs_pending
 WHEN new.queue='broken' BEGIN SELECT RAISE(ABORT,'rejected'); END`)
	mustOK(t, err)
	const members Queue[int] = "members"
	for _, queue := range []Queue[job.BatchResult]{"broken", "finish"} {
		_, batchErr := StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: queue}}, func(tx record.Tx, id job.BatchID) error {
			return members.EnqueueWith(ctx, tx, 1, job.Options{Batch: id})
		})
		mustOK(t, batchErr)
	}
	_, err = members.ClearReadyInBatches(ctx, db, 2)
	mustOK(t, err)
	var delivered int
	handler := Queue[job.BatchResult]("finish").Handle(func(context.Context, int64, job.BatchResult) error { delivered++; return nil })
	runtime := Runtime{Handlers: []Handler{handler}, Dispatcher: Dispatcher{BatchSize: 1}}
	invalid := runtime
	invalid.Scheduler = Scheduler{Interval: -1}
	if checkErr := invalid.Check(db); checkErr == nil {
		t.Fatal("accepted an invalid scheduler")
	}
	mustOK(t, runtime.Drain(ctx, db))
	if delivered != 1 {
		t.Fatalf("delivered %d callbacks, want 1", delivered)
	}
}

func TestRuntimeRun(t *testing.T) {
	t.Parallel()
	pool, _ := openQueue(t)
	db := sqlite.Wrap(pool)
	const q Queue[int] = "runtime-startup"
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	mustOK(t, q.Submit(ctx, db, 42))
	var delivered int
	runtime := Runtime{Handlers: []Handler{q.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, value int) error {
		var services int
		if err := record.ScanRow(ctx, tx, "SELECT count(*) FROM grail_jobs_processes WHERE kind IN ('worker','dispatcher')", nil, &services); err != nil {
			return err
		}
		if services != 2 {
			t.Errorf("started before service registration, got %d services", services)
		}
		return tx.AfterCommit(func() { delivered = value; stop() })
	})}}
	mustOK(t, runtime.Run(ctx, db))
	if delivered != 42 {
		t.Fatalf("delivered %d, want 42", delivered)
	}
	var remaining int
	mustOK(t, record.ScanRow(t.Context(), db, "SELECT count(*) FROM grail_jobs_processes", nil, &remaining))
	if remaining != 0 {
		t.Fatalf("left %d registrations after shutdown", remaining)
	}
}

func TestRuntimeInvalidRegistration(t *testing.T) {
	t.Parallel()
	pool, _ := openQueue(t)
	db := sqlite.Wrap(pool)
	ctx := t.Context()
	bad := Runtime{Callbacks: []CallbackProducer{{}}}
	if err := bad.Run(ctx, db); err == nil {
		t.Fatal("started with an invalid callback")
	}
	if err := (Runtime{}).RunProcesses(ctx, nil); err == nil {
		t.Fatal("accepted a missing process pool")
	}
	if _, err := (Dispatcher{BatchSize: -1}).BatchMaintenance(db)(ctx); err == nil {
		t.Fatal("accepted a negative batch size")
	}
	if _, err := (Dispatcher{}).BatchMaintenance(nil)(ctx); err == nil {
		t.Fatal("accepted a missing maintenance pool")
	}
	if err := (Runtime{Handlers: []Handler{{}}}).Check(db); err == nil {
		t.Fatal("accepted an empty handler")
	}
}
