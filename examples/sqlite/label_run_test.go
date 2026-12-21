package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestBulkLabelRun(t *testing.T) {
	ctx, shop := catalog(t)
	db := shop.DB
	id, err := sqlitejob.StartBatch(ctx, sqlite.Wrap(db), sqlitejob.BatchOptions{}, func(tx record.Tx, id job.BatchID) error {
		opts := job.Options{Batch: id, Concurrency: job.Concurrency{Key: "printer"}}
		if err := ReprintLabels(ctx, tx, []int64{1, 100}, opts); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("missing product: %v", err)
		}
		if err := ReprintLabels(ctx, tx, []int64{2, 1, 2}, opts); err != nil {
			return err
		}
		opts.Priority = -5
		if err := ReprintLabels(ctx, tx, []int64{3}, opts); err != nil {
			return err
		}
		opts.At = time.Now().Add(time.Hour)
		return ReprintLabels(ctx, tx, []int64{2}, opts)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, adjustErr := (Stock{}).Adjust(ctx, db, 1, 10); adjustErr != nil {
		t.Fatal(adjustErr)
	}
	var printed []StockChange
	poll, registerErr := Labels.Handle(func(ctx context.Context, _ int64, v StockChange) error {
		printed = append(printed, v)
		return nil
	}).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	for range 4 {
		worked, pollErr := poll(ctx)
		if pollErr != nil {
			t.Fatal(pollErr)
		}
		if !worked {
			break
		}
	}
	want := []StockChange{{2, 5, 0}, {3, 0, 0}, {1, 4, 0}}
	if !slices.Equal(printed, want) {
		t.Fatalf("printed %+v want %+v", printed, want)
	}
	b, err := jobadmin.SQLiteBatch(ctx, db, id)
	if err != nil || b.Total != 4 || b.Completed != 3 || b.Pending != 1 {
		t.Fatal(b, err)
	}
}

func TestRecurringShelfLabels(t *testing.T) {
	ctx, shop := catalog(t)
	db := shop.DB
	now := time.Now().UTC()
	daily := fmt.Sprintf("0 %d * * *", now.Add(-12*time.Hour).Hour())
	task, err := sqlitejob.Recurring("mugs", daily, Labels, StockChange{ProductID: 3}, job.Options{})
	if err != nil {
		t.Fatal(err)
	}
	start := func() sqlitejob.Scheduler {
		s := sqlitejob.Scheduler{CatchUp: true, Static: []sqlitejob.Task{task}, Producers: []sqlitejob.ScheduledProducer{ShelfLabels()}}
		if syncErr := s.Sync(ctx, db); syncErr != nil {
			t.Fatal(syncErr)
		}
		return s
	}
	s := start()
	// Two missed days. The first run skips an empty shelf.
	due := now.Truncate(time.Hour).Add(-36 * time.Hour)
	if _, execErr := db.ExecContext(ctx, "UPDATE grail_jobs_recurring_tasks SET next_at=?", due.UnixMilli()); execErr != nil {
		t.Fatal(execErr)
	}
	if n, tickErr := s.Tick(ctx, db); tickErr != nil || n != 0 {
		t.Fatal(n, tickErr)
	}
	stock := Stock{}
	if _, adjustErr := stock.Adjust(ctx, db, 3, 7); adjustErr != nil {
		t.Fatal(adjustErr)
	}
	if _, execErr := db.ExecContext(ctx, `CREATE TRIGGER offline BEFORE INSERT ON grail_jobs_pending BEGIN SELECT raise(ABORT,'offline'); END`); execErr != nil {
		t.Fatal(execErr)
	}
	if n, tickErr := s.Tick(ctx, db); tickErr == nil || n != 0 {
		t.Fatal(n, tickErr)
	}
	if _, execErr := db.ExecContext(ctx, "DROP TRIGGER offline"); execErr != nil {
		t.Fatal(execErr)
	}
	if _, adjustErr := stock.Adjust(ctx, db, 3, 2); adjustErr != nil {
		t.Fatal(adjustErr)
	}
	for _, want := range []int{1, 0} {
		if n, tickErr := start().Tick(ctx, db); tickErr != nil || n != want {
			t.Fatal(n, tickErr)
		}
	}
	var printed StockChange
	registered, registerErr := Labels.Handle(func(_ context.Context, _ int64, v StockChange) error { printed = v; return nil }).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	worked, err := registered(ctx)
	if err != nil || !worked || printed != (StockChange{3, 9, 2}) {
		t.Fatal(printed, worked, err)
	}
}

func TestLabelReport(t *testing.T) {
	ctx, shop := catalog(t)
	db := shop.DB
	finish := sqlitejob.BatchCallback{Queue: LabelReports, RequireProducer: true}
	callbacks, callbackErr := sqlitejob.BatchCallbacks(db, LabelReportProducer())
	if callbackErr != nil {
		t.Fatal(callbackErr)
	}
	offline := errors.New("printer offline")
	printLabel, registerErr := sqlitejob.Runner[StockChange]{Queue: Labels, Attempts: 1}.Handle(func(_ context.Context, _ int64, v StockChange) error {
		if v.ProductID == 2 {
			return offline
		}
		return nil
	}).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	var ids []job.BatchID
	for _, selected := range [][]int64{nil, {1}, {1, 2}} {
		id, err := sqlitejob.StartBatch(ctx, sqlite.Wrap(db), sqlitejob.BatchOptions{OnFinish: finish}, func(tx record.Tx, id job.BatchID) error {
			return ReprintLabels(ctx, tx, selected, job.Options{Batch: id})
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		for _, product := range selected {
			ok, err := printLabel(ctx)
			if !ok || product == 2 && !errors.Is(err, offline) || product != 2 && err != nil {
				t.Fatal(ok, err)
			}
		}
		if ok, err := callbacks(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	const staff = "printer@example.org"
	poll, registerErr := CaptureLabelReports(db, staff)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	expect := func(want ...mailer.Message) {
		t.Helper()
		worked, err := poll(ctx)
		if err != nil || worked != (want != nil) {
			t.Fatal(worked, err)
		}
		if !worked {
			return
		}
		got, err := deliveries.AllSQLite(ctx, db)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(got, err)
		}
	}
	routine := mailer.Message{To: []mail.Address{{Address: staff}}, Subject: fmt.Sprintf("Label run %d", ids[1]), Body: "1 printed, 0 failed."}
	failed := mailer.Message{To: []mail.Address{{Address: staff}}, Subject: fmt.Sprintf("Label run %d", ids[2]), Body: "1 printed, 1 failed."}
	// The failure jumps the queue. Inspection still orders by job ID.
	expect(failed)
	expect(routine, failed)
	expect()
}

func TestPrintRequest(t *testing.T) {
	ctx, shop := catalog(t)
	db := shop.DB
	request := PrintRequest()
	p, err := (Stock{}).Adjust(ctx, db, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []StockChange{{ProductID: 1}, {ProductID: 3}} {
		if err := request.Submit(ctx, sqlite.Wrap(db), v); !errtree.Exact(err, job.ErrAborted) {
			t.Fatal(v, err)
		}
	}
	if err := request.Submit(ctx, sqlite.Wrap(db), StockChange{ProductID: 1, Count: 999, Revision: p.LockVersion}); err != nil {
		t.Fatal(err)
	}
	var printed []StockChange
	poll, registerErr := Labels.Handle(func(_ context.Context, _ int64, v StockChange) error { printed = append(printed, v); return nil }).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	for _, want := range []bool{true, false} {
		if ok, err := poll(ctx); ok != want || err != nil {
			t.Fatal(ok, err)
		}
	}
	if !slices.Equal(printed, []StockChange{{1, 14, p.LockVersion}}) {
		t.Fatal(printed)
	}
}
