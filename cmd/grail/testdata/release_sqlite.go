package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func TestUpgrade(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", "db/development.sqlite3?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	records := sqlite.Wrap(db)
	const q sqlitejob.Queue[string] = "shop.print"
	env := job.Environment{Locale: "fr-CA", TimeZone: "America/Toronto", RequestID: "shop-print"}
	limit := job.Concurrency{Group: "products", Key: "Tea"}
	if os.Getenv("SHOP_STAGE") == "enqueue" {
		const receipts sqlitejob.Queue[string] = "shop.receipts"
		if err := receipts.Submit(ctx, records, "Coffee"); err != nil {
			t.Fatal(err)
		}
		receiptsPoll, registerErr := receipts.HandleTx(func(ctx context.Context, tx record.Tx, id int64, name string) error {
			return deliveries.Capture(ctx, tx, id, receipt(name))
		}).Poll(records)
		if registerErr != nil {
			t.Fatal(registerErr)
		}
		ok, err := receiptsPoll(ctx)
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		task, err := sqlitejob.Recurring("print.daily", "0 9 * * *", q, "Tea", job.Options{Priority: -5, Concurrency: limit})
		if err != nil {
			t.Fatal(err)
		}
		scheduler := sqlitejob.Scheduler{Static: []sqlitejob.Task{task}}
		if err := scheduler.Sync(ctx, records); err != nil {
			t.Fatal(err)
		}
		// Advance the fixture without sleeping until the next business day.
		if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_recurring_tasks SET next_at=0"); err != nil {
			t.Fatal(err)
		}
		submit, err := job.WithEnvironment(ctx, env)
		if err != nil {
			t.Fatal(err)
		}
		var scheduled []job.Event
		submit = job.WithObserver(submit, func(_ context.Context, e job.Event) { scheduled = append(scheduled, e) })
		if n, err := scheduler.Tick(submit, records); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if len(scheduled) != 1 || scheduled[0].Kind != job.EnqueueRecurring || scheduled[0].JobID == 0 || scheduled[0].TaskKey != "print.daily" || scheduled[0].InTransaction {
			t.Fatal(scheduled)
		}
		offline := errors.New("printer offline")
		runner := sqlitejob.Runner[string]{Queue: q, Rules: []sqlitejob.Rule[string]{
			{Name: "printer", Match: func(err error) bool { return errors.Is(err, offline) }, Attempts: 2, Wait: job.Fixed(0, 0)},
		}}
		retryPoll, registerErr := runner.Handle(func(context.Context, int64, string) error {
			return offline
		}).Poll(records)
		if registerErr != nil {
			t.Fatal(registerErr)
		}
		for range 2 {
			if worked, err := retryPoll(ctx); !worked || !errors.Is(err, offline) {
				t.Fatal(worked, err)
			}
		}
		checkStocktake(t, records)
		return
	}
	captured, err := deliveries.All(ctx, records)
	checkReceipt(t, captured, err)
	checkStocktake(t, records)
	const check sqlitejob.Queue[int] = "shop.check"
	const audit sqlitejob.Queue[job.BatchResult] = "shop.audit"
	id, err := sqlitejob.StartBatch(ctx, records, sqlitejob.BatchOptions{OnFinish: sqlitejob.BatchCallback{Queue: audit}}, func(tx record.Tx, id job.BatchID) error {
		return check.EnqueueWith(ctx, tx, 1, job.Options{Priority: -10, Concurrency: limit, Batch: id})
	})
	if err != nil {
		t.Fatal(err)
	}
	if stats, err := check.Stats(ctx, records); err != nil || stats.Blocked != 1 {
		t.Fatal(stats, err)
	}
	var trace []job.Event
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.BatchID == id || e.Kind == job.SweepStalledBatches {
			trace = append(trace, e)
		}
	})
	checked := false
	poll, err := sqlitejob.Select(records, nil,
		sqlitejob.Runner[int]{Queue: check}.Handle(func(ctx context.Context, _ int64, want int) error {
			if job.CurrentEnvironment(ctx) != (job.Environment{}) {
				return errors.New("printer environment leaked into stock check")
			}
			var n int
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM products WHERE name='Tea'").Scan(&n); err != nil {
				return err
			}
			if n != want {
				return errors.New("check ran before printing")
			}
			checked = true
			return nil
		}),
		sqlitejob.Runner[string]{Queue: q}.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, name string) error {
			if job.CurrentEnvironment(ctx) != env {
				return errors.New("lost printer environment on replay")
			}
			_, err := domain.Products.Create(ctx, tx, domain.Products.Name.Set(name), domain.Products.InventoryCount.Set(1))
			return err
		}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, true, false} {
		if worked, err := poll(ctx); err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
	if worked, err := (sqlitejob.Dispatcher{}).BatchMaintenance(records)(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if len(trace) != 4 || trace[0].Kind != job.Completed || trace[1].Kind != job.BatchProgress || trace[1].CompletedJobs != 1 || trace[2].Kind != job.FinishBatch || trace[2].CompletedJobs != 1 || trace[3].Affected != 1 {
		t.Fatal(trace)
	}
	auditPoll, registerErr := audit.Handle(func(_ context.Context, _ int64, result job.BatchResult) error {
		if result.ID != id || result.Completed != 1 || result.Total != 1 || result.Failed != 0 {
			return errors.New("wrong print audit")
		}
		return nil
	}).Poll(records)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if worked, err := auditPoll(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if !checked {
		t.Fatal("check did not run")
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM products WHERE name='Tea'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

// The first module version checkpoints one product. The next version must
// resume from the same job and only then enqueue the audit.
func checkStocktake(t *testing.T, records record.DB) {
	t.Helper()
	ctx := t.Context()
	first := os.Getenv("SHOP_STAGE") == "enqueue"
	const q sqlitejob.Queue[string] = "shop.stocktake"
	const audit sqlitejob.Queue[job.BatchResult] = "shop.stocktake.audit"
	if first {
		_, err := sqlitejob.StartBatch(ctx, records, sqlitejob.BatchOptions{OnSuccess: sqlitejob.BatchCallback{Queue: audit}}, func(tx record.Tx, id job.BatchID) error {
			return q.EnqueueWith(ctx, tx, "Coffee", job.Options{Batch: id, Concurrency: job.Concurrency{Key: "warehouse"}})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	r := sqlitejob.Runner[string]{Queue: q, Attempts: 1, Resume: &sqlitejob.ResumePolicy[string]{Wait: job.Fixed(0, 0)}}
	stocktakePoll, registerErr := r.HandleTx(func(ctx context.Context, tx record.Tx, id int64, name string) error {
		return job.RunCursor(ctx, job.Step{Name: "stocktake"}, int64(0), func(c *job.Cursor[int64]) error {
			if first {
				if _, err := domain.Products.Create(ctx, tx, domain.Products.Name.Set(name), domain.Products.InventoryCount.Set(1)); err != nil {
					return err
				}
				return c.Pause(id)
			}
			if !c.Resumed() || c.Value() != id {
				return errors.New("missing stocktake checkpoint")
			}
			var n int
			if err := record.ScanRow(ctx, tx, "SELECT count(*) FROM products WHERE name=?", []any{name}, &n); err != nil {
				return err
			}
			if n != 1 {
				return errors.New("first stocktake page missing or duplicated")
			}
			return nil
		})
	}).Poll(records)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	ok, err := stocktakePoll(ctx)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if done, err := (sqlitejob.Dispatcher{}).BatchMaintenance(records)(ctx); err != nil || done == first {
		t.Fatal(done, err)
	}
	// Polling even the audit queue dispatches all due schedules. Leave
	// the checkpoint for the upgraded CLI to admit.
	if first {
		if stats, err := audit.Stats(ctx, records); err != nil || stats != (job.Stats{}) {
			t.Fatal(stats, err)
		}
		if stats, err := q.Stats(ctx, records); err != nil || stats.Scheduled != 1 {
			t.Fatal(stats, err)
		}
		return
	}
	auditPoll, registerErr := audit.Handle(func(_ context.Context, _ int64, r job.BatchResult) error {
		if r.Completed != 1 || r.Total != 1 {
			return errors.New("wrong stocktake counts")
		}
		return nil
	}).Poll(records)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if worked, err := auditPoll(ctx); err != nil || !worked {
		t.Fatal(worked, err)
	}
}
