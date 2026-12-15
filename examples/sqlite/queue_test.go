package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"grail/examples/sqlite/inventory"
	"grail/internal/sqlitejob"
	"grail/job"
	"grail/record/sqlite"
	"grail/report"
)

const labelsQueue sqlitejob.Queue[StockChange] = "inventory.labels"

func TestStockJobs(t *testing.T) {
	if path := os.Getenv("GRAIL_TEST_CRASH_SHOP"); path != "" {
		db, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sqlitejob.Take(t.Context(), db, string(labelsQueue)); err != nil {
			t.Fatal(err)
		}
		os.Exit(23) // Lose the worker without closing the connection or acknowledging.
	}
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "shop.db")
	open := func() *sql.DB {
		t.Helper()
		db, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := open()
	workers := []*sql.DB{open(), open(), open(), open()}
	if _, err := db.ExecContext(ctx, sqlitejob.Schema+`
 CREATE TABLE printed(revision INTEGER NOT NULL);`); err != nil {
		t.Fatal(err)
	}
	item, err := (inventory.ProductInput{Name: "Tea", InventoryCount: 3}).Create(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	abort := errors.New("cancelled")
	submit := func(outcome error) error {
		_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
			updated, err := (Stock{DB: db}).UpdateIn(ctx, tx, item, 5)
			if err != nil {
				return struct{}{}, err
			}
			change := StockChange{updated.ID, updated.InventoryCount, updated.LockVersion}
			if err := labelsQueue.Enqueue(ctx, tx, change); err != nil {
				return struct{}{}, err
			}
			var visible int
			if err := workers[0].QueryRowContext(ctx, "SELECT count(*) FROM grail_jobs_pending").Scan(&visible); err != nil || visible != 0 {
				t.Fatal(visible, err)
			}
			return struct{}{}, outcome
		})
		return err
	}
	if err := submit(abort); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	current, err := inventory.Products.Find(ctx, db, item.ID)
	if err != nil || current.InventoryCount != 3 || current.LockVersion != item.LockVersion {
		t.Fatal(current, err)
	}
	idle := func(queue string) {
		t.Helper()
		if c, err := sqlitejob.Take(ctx, db, queue); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(c, err)
		}
	}
	idle(string(labelsQueue))
	if err := submit(nil); err != nil {
		t.Fatal(err)
	}
	idle("unrelated")
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStockJobs$")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_CRASH_SHOP="+path)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("worker: %v %s", err, out)
	}
	idle(string(labelsQueue))
	expire := func() {
		t.Helper()
		if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0"); err != nil {
			t.Fatal(err)
		}
	}
	expire()
	stale := raceForStockJob(t, workers)
	var change StockChange
	if err := json.Unmarshal(stale.Payload, &change); err != nil || change != (StockChange{item.ID, 5, item.LockVersion + 1}) || stale.Attempt != 2 {
		t.Fatal(change, stale.Attempt, err)
	}
	// Rollback must restore the fenced claim along with the application data.
	printLabel := func(c sqlitejob.Claim, outcome error) error {
		_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
			if _, err := tx.ExecContext(ctx, "INSERT INTO printed VALUES(?)", change.Revision); err != nil {
				return struct{}{}, err
			}
			if err := c.Finish(ctx, tx); err != nil {
				return struct{}{}, err
			}
			return struct{}{}, outcome
		})
		return err
	}
	if err := printLabel(stale, abort); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	expire()
	if err := printLabel(stale, nil); !errors.Is(err, sqlitejob.ErrLost) {
		t.Fatalf("expired worker finished before replacement: %v", err)
	}
	replacement := raceForStockJob(t, workers)
	if replacement.ID != stale.ID || replacement.Attempt != 3 || !bytes.Equal(replacement.Payload, stale.Payload) {
		t.Fatal(replacement)
	}
	if err := printLabel(stale, nil); !errors.Is(err, sqlitejob.ErrLost) {
		t.Fatalf("stale worker finished after replacement: %v", err)
	}
	if err := printLabel(replacement, nil); err != nil {
		t.Fatal(err)
	}
	if err := printLabel(replacement, nil); !errors.Is(err, sqlitejob.ErrLost) {
		t.Fatalf("repeated completion: %v", err)
	}
	idle(string(labelsQueue))
	var labels int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM printed").Scan(&labels); err != nil || labels != 1 {
		t.Fatal(labels, err)
	}
}

func raceForStockJob(t *testing.T, workers []*sql.DB) sqlitejob.Claim {
	t.Helper()
	type result struct {
		claim sqlitejob.Claim
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, len(workers))
	for _, db := range workers {
		go func() {
			<-start
			c, err := sqlitejob.Take(t.Context(), db, string(labelsQueue))
			results <- result{c, err}
		}()
	}
	close(start)
	var winners []sqlitejob.Claim
	for range workers {
		r := <-results
		if r.err == nil {
			winners = append(winners, r.claim)
		} else if !errors.Is(r.err, sql.ErrNoRows) {
			t.Error(r.err)
		}
	}
	if len(winners) != 1 {
		t.Fatalf("got %d claims", len(winners))
	}
	return winners[0]
}

func TestLabelWorkerShutdown(t *testing.T) {
	for _, mode := range []string{"finish", "release", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.ExecContext(ctx, sqlitejob.Schema); err != nil {
				t.Fatal(err)
			}
			change := StockChange{ProductID: 7, Count: 9, Revision: 2}
			if err := labelsQueue.Enqueue(ctx, db, change); err != nil {
				t.Fatal(err)
			}
			// Interrupt the last allowed attempt. Only a clean release
			// should make another handler invocation possible.
			if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET attempts=4"); err != nil {
				t.Fatal(err)
			}
			run, stop := context.WithCancel(ctx)
			defer stop()
			failure := errors.New("printer unavailable")
			var reported error
			poll := labelsQueue.Poll(db, func(handler context.Context, _ int64, got StockChange) error {
				if got != change {
					return errors.New("invalid stock change")
				}
				stop()
				if mode == "finish" {
					return nil
				}
				<-handler.Done()
				if mode == "mixed" {
					return errors.Join(handler.Err(), failure)
				}
				return fmt.Errorf("interrupted: %w", handler.Err())
			})
			worker := job.Worker{Queues: []job.Poll{poll}, Grace: time.Millisecond, OnError: func(err error) { reported = err }}
			if err := worker.Run(run); err != nil || ctx.Err() != nil {
				t.Fatal(err, ctx.Err())
			}
			if mode == "mixed" {
				if !errors.Is(reported, failure) {
					t.Fatal(reported)
				}
				var n int
				if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grail_jobs_pending WHERE failed_at IS NOT NULL").Scan(&n); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				return
			}
			if reported != nil {
				t.Fatal(reported)
			}
			printed := 0
			worker.Queues = []job.Poll{labelsQueue.Poll(db, func(_ context.Context, _ int64, got StockChange) error {
				if got != change {
					return errors.New("changed payload")
				}
				printed++
				return nil
			})}
			if err := worker.Drain(ctx); err != nil || (mode == "release") != (printed == 1) {
				t.Fatal(err, printed)
			}
		})
	}
}

// A malformed label must not delay the next valid one or report a transient
// retry as a poll outage. Force the retry due instead of sleeping.
func TestLabelWorkerFailures(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, sqlitejob.Schema); err != nil {
		t.Fatal(err)
	}
	var invalidID int64
	if err := db.QueryRowContext(ctx, "INSERT INTO grail_jobs_pending(queue,payload) VALUES(?,?) RETURNING id", string(labelsQueue), []byte(`{"product_id":`)).Scan(&invalidID); err != nil {
		t.Fatal(err)
	}
	if err := labelsQueue.Enqueue(ctx, db, StockChange{7, 9, 2}); err != nil {
		t.Fatal(err)
	}
	var events []report.Event
	ctx = report.WithSubscriber(ctx, "labels", func(_ context.Context, e report.Event) { events = append(events, e) })
	run, stop := context.WithCancel(ctx)
	defer stop()
	var printed []StockChange
	var printedID int64
	poll := labelsQueue.Poll(db, func(_ context.Context, id int64, label StockChange) error {
		printedID = id
		printed = append(printed, label)
		stop()
		return nil
	})
	var failure error
	worker := job.Worker{Queues: []job.Poll{poll}, Interval: time.Hour, OnError: func(err error) { failure = err }}
	if err := worker.Run(run); err != nil {
		t.Fatal(err)
	}
	if _, ok := errors.AsType[*json.SyntaxError](failure); !ok || len(events) != 0 || len(printed) != 1 || printed[0] != (StockChange{7, 9, 2}) {
		t.Fatal(failure, len(events), printed)
	}
	for attempt := 2; attempt <= 5; attempt++ {
		if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE id=?", invalidID); err != nil {
			t.Fatal(err)
		}
		if _, ok := errors.AsType[*json.SyntaxError](worker.Drain(ctx)); !ok || (attempt < 5 && len(events) != 0) || len(printed) != 1 {
			t.Fatalf("attempt %d: reports %d printed %v", attempt, len(events), printed)
		}
	}
	if len(events) != 1 {
		t.Fatal("expected one failure report", len(events))
	}
	e := events[0]
	if _, ok := errors.AsType[*json.SyntaxError](e.Err); !ok || e.Source != "application.active_job" || e.Handled || e.Fields["job_id"] != fmt.Sprint(invalidID) || e.Fields["queue"] != string(labelsQueue) || e.Fields["attempt"] != "5" {
		t.Fatal(e)
	}
	// Simulate an operator correcting the parked payload before retry.
	if _, err := db.ExecContext(ctx, `UPDATE grail_jobs_pending SET payload=? WHERE id=? AND failed_at IS NOT NULL`, []byte(`{"product_id":8,"count":1,"revision":3}`), invalidID); err != nil {
		t.Fatal(err)
	}
	if ok, err := sqlitejob.Retry(ctx, db, invalidID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := worker.Drain(ctx); err != nil || len(events) != 1 || printedID != invalidID || len(printed) != 2 || printed[1] != (StockChange{8, 1, 3}) {
		t.Fatal(err, len(events), printed)
	}
}
