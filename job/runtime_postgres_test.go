package job

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestRuntimeDrain(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := pg.Wrap(testdb.Postgres(t, Migrations()))
	const members Queue[int] = "reports"
	const finished Queue[BatchResult] = "notices"
	var total int
	var callback BatchID
	task, err := Recurring("hourly", "@every 1h", members, 8, Options{})
	check(t, err)
	runtime := Runtime{
		Scheduler: Scheduler{Static: []Task{task}},
		Callbacks: []CallbackProducer{ForCallbacks(Producer[BatchResult]{Queue: finished})},
		Handlers: []Handler{
			members.HandleTx(func(_ context.Context, tx record.Tx, _ int64, n int) error {
				return tx.AfterCommit(func() { total += n })
			}),
			finished.Handle(func(_ context.Context, _ int64, b BatchResult) error {
				callback = b.ID
				return nil
			}),
		},
	}
	id, err := StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: finished, RequireProducer: true}}, func(tx record.Tx, id BatchID) error {
		return members.EnqueueAllWith(ctx, tx, []int{3, 4}, Options{Batch: id})
	})
	check(t, err)
	invalid := runtime
	invalid.Scheduler = Scheduler{Interval: -1}
	if checkErr := invalid.Check(db); checkErr == nil {
		t.Fatal("accepted invalid scheduler")
	}
	invalid = runtime
	invalid.Queues = []string{"unregistered"}
	if checkErr := invalid.Check(db); checkErr == nil {
		t.Fatal("accepted unregistered queue")
	}
	check(t, runtime.Check(db))
	var count int
	check(t, record.ScanRow(ctx, db, "SELECT count(*) FROM grail_jobs.recurring_tasks", nil, &count))
	if count != 0 || total != 0 || callback != 0 {
		t.Fatal("Check changed the schedule or performed work")
	}
	check(t, runtime.Drain(ctx, db))
	if total != 7 || callback != id {
		t.Fatalf("processed %d, callback %d, want 7 and %d", total, callback, id)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now()-interval '1 second'")
	check(t, err)
	check(t, runtime.Drain(ctx, db))
	if total != 15 {
		t.Fatalf("scheduled task was not drained, total %d", total)
	}
}

func TestRuntimeDrainPastFailedBatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := pg.Wrap(testdb.Postgres(t, Migrations()))
	_, err := db.Exec(ctx, `ALTER TABLE grail_jobs.pending ADD CONSTRAINT reject_broken CHECK (queue <> 'broken');
 INSERT INTO grail_jobs.batches(description,metadata,started_at,on_finish)
 VALUES ('first','{}',now()-interval '2 days','{"Queue":"broken","Priority":0}'),
 ('second','{}',now()-interval '1 day','{"Queue":"finish","Priority":0}')`)
	check(t, err)
	var delivered int
	handler := Queue[BatchResult]("finish").Handle(func(context.Context, int64, BatchResult) error { delivered++; return nil })
	runtime := Runtime{Handlers: []Handler{handler}, Dispatcher: Dispatcher{BatchSize: 1}}
	check(t, runtime.Drain(ctx, db))
	if delivered != 1 {
		t.Fatalf("delivered %d callbacks, want 1", delivered)
	}
}

func TestRuntimeRun(t *testing.T) {
	t.Parallel()
	db := pg.Wrap(testdb.Postgres(t, Migrations()))
	const q Queue[int] = "runtime-startup"
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	check(t, q.Submit(ctx, db, 42))
	var delivered int
	runtime := Runtime{Handlers: []Handler{q.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, value int) error {
		var services int
		if err := record.ScanRow(ctx, tx, "SELECT count(*) FROM grail_jobs.processes WHERE kind IN ('worker','dispatcher')", nil, &services); err != nil {
			return err
		}
		if services != 2 {
			t.Errorf("started before service registration, got %d services", services)
		}
		return tx.AfterCommit(func() { delivered = value; stop() })
	})}}
	check(t, runtime.Run(ctx, db))
	if delivered != 42 {
		t.Fatalf("delivered %d, want 42", delivered)
	}
	var remaining int
	check(t, record.ScanRow(t.Context(), db, "SELECT count(*) FROM grail_jobs.processes", nil, &remaining))
	if remaining != 0 {
		t.Fatalf("left %d registrations after shutdown", remaining)
	}
}

func TestRuntimeName(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		const q Queue[int] = "wraps"
		task, err := Recurring("hourly", "@every 1h", q, 1, Options{})
		check(t, err)
		handler := q.Handle(func(context.Context, int64, int) error { return nil })
		if handler.Queue() != "wraps" || task.Key() != "hourly" {
			t.Fatal(handler.Queue(), task.Key())
		}
		for name, want := range map[string][]string{
			"":      {"worker", "dispatcher", "scheduler"},
			"wraps": {"wraps worker", "wraps dispatcher", "wraps scheduler"},
		} {
			r := Runtime{Name: name, Handlers: []Handler{handler}, Scheduler: Scheduler{Static: []Task{task}}}
			processes, planErr := r.plan(db)
			check(t, planErr)
			var got []string
			for _, p := range processes {
				got = append(got, p.name)
			}
			if !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
		}
	})
}

func TestRuntimeInvalidRegistration(t *testing.T) {
	t.Parallel()
	db := pg.Wrap(testdb.Postgres(t, Migrations()))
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
}
