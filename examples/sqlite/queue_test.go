package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	queues "github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

func TestStockJobCrash(t *testing.T) {
	ctx := t.Context()
	if path := os.Getenv("GRAIL_TEST_CRASH_SHOP"); path != "" {
		db, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		crash := func() { os.Exit(23) }
		point := os.Getenv("GRAIL_TEST_CRASH_POINT")
		switch point {
		case "claimed":
			poll, registerErr := Labels.Handle(func(context.Context, int64, StockChange) error { crash(); return nil }).Poll(db)
			if registerErr != nil {
				t.Fatal(registerErr)
			}
			worker := job.Worker{Queues: []job.Poll{poll}}
			err = (job.Supervisor{}).RunSQLite(ctx, db, worker.Process("printer"))
		case "before commit":
			claim, takeErr := sqlitejob.Take(ctx, db, string(Labels))
			if takeErr != nil {
				t.Fatal(takeErr)
			}
			var change StockChange
			if decodeErr := json.Unmarshal(claim.Payload, &change); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			_, runErr := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
				if writeLabelErr := writeLabel(ctx, tx, claim, change.Revision); writeLabelErr != nil {
					return struct{}{}, writeLabelErr
				}
				crash()
				return struct{}{}, nil
			})
			t.Fatalf("manual worker did not exit: %v", runErr)
		case "during handler", "after commit":
			poll, registerErr := Labels.HandleTx(func(ctx context.Context, tx *sqlite.Tx, _ int64, change StockChange) error {
				if _, execErr := tx.ExecContext(ctx, "INSERT INTO printed VALUES(?)", change.Revision); execErr != nil {
					return execErr
				}
				if point == "during handler" {
					crash()
				}
				return sqlite.AfterCommit(tx, crash)
			}).Poll(db)
			if registerErr != nil {
				t.Fatal(registerErr)
			}
			_, err = poll(ctx)
		}
		t.Fatalf("worker did not exit at crash point: %v", err)
	}

	t.Parallel()
	path := filepath.Join(t.TempDir(), "shop.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	if _, execErr := db.ExecContext(ctx, "CREATE TABLE printed(revision INTEGER NOT NULL)"); execErr != nil {
		t.Fatal(execErr)
	}
	if submitErr := Labels.Submit(ctx, db, StockChange{1, 5, 2}); submitErr != nil {
		t.Fatal(submitErr)
	}

	var attempts, printed int
	for i, point := range []string{"claimed", "during handler", "before commit"} {
		crashStockWorker(t, path, point)
		if point == "claimed" {
			rows, sqLiteProcessesErr := job.SQLiteProcesses(ctx, db)
			if sqLiteProcessesErr != nil || len(rows) != 1 || rows[0].Name != "printer" || rows[0].PID == os.Getpid() {
				t.Fatal(rows, sqLiteProcessesErr)
			}
			if _, opErr := db.ExecContext(ctx, "UPDATE grail_jobs_processes SET expires_at=0"); opErr != nil {
				t.Fatal(opErr)
			}
			if n, pruneSQLiteProcessesErr := job.PruneSQLiteProcesses(ctx, db, 1); n != 1 || pruneSQLiteProcessesErr != nil {
				t.Fatal(n, pruneSQLiteProcessesErr)
			}
			if _, opErr := sqlitejob.Take(ctx, db, string(Labels)); !errors.Is(opErr, sql.ErrNoRows) {
				t.Fatal("prune released live job", opErr)
			}
		}
		err = db.QueryRowContext(ctx, `SELECT attempts, (SELECT count(*) FROM printed)
        FROM grail_jobs_pending WHERE token IS NOT NULL`).Scan(&attempts, &printed)
		if err != nil || attempts != i+1 || printed != 0 {
			t.Fatalf("%s: attempts=%d printed=%d err=%v", point, attempts, printed, err)
		}
		if _, execErr := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0"); execErr != nil {
			t.Fatal(execErr)
		}
	}
	crashStockWorker(t, path, "after commit")
	var pending, revision int
	err = db.QueryRowContext(ctx, `SELECT count(*), min(revision),
		(SELECT count(*) FROM grail_jobs_pending) FROM printed`).Scan(&printed, &revision, &pending)
	if err != nil || printed != 1 || revision != 2 || pending != 0 {
		t.Fatalf("after commit: printed=%d revision=%d pending=%d err=%v", printed, revision, pending, err)
	}
}

func crashStockWorker(t *testing.T, path, point string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := testcases.Reexec(ctx, "-test.run=^TestStockJobCrash$")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_CRASH_SHOP="+path, "GRAIL_TEST_CRASH_POINT="+point)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("worker: %v %s", err, out)
	}
}

func writeLabel(ctx context.Context, tx *sqlite.Tx, c sqlitejob.Claim, revision int64) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO printed VALUES(?)", revision); err != nil {
		return err
	}
	return c.Finish(ctx, tx)
}

func TestStockJobs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "shop.db")
	open := func() *sql.DB {
		t.Helper()
		db, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { testcases.Close(t, db) })
		return db
	}
	db := open()
	workers := []*sql.DB{open(), open(), open(), open()}
	if _, err := db.ExecContext(ctx, `
 CREATE TABLE printed(revision INTEGER NOT NULL);`); err != nil {
		t.Fatal(err)
	}
	item, err := (inventory.ProductInput{Name: "Tea", InventoryCount: 3}).Create(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	abort := errors.New("cancelled")
	due := time.Date(2050, 1, 1, 9, 0, 0, 1, time.FixedZone("shop", -5*3600))
	submit := func(outcome error) error {
		_, transactionErr := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
			stock := Stock{LabelAt: &due}
			if _, updateErr := stock.Update(ctx, tx, item, 5); updateErr != nil {
				return struct{}{}, updateErr
			}
			var visible int
			if scanErr := workers[0].QueryRowContext(ctx, "SELECT count(*) FROM grail_jobs_pending").Scan(&visible); scanErr != nil || visible != 0 {
				t.Fatal(visible, scanErr)
			}
			return struct{}{}, outcome
		})
		return transactionErr
	}
	if submitErr := submit(abort); !errors.Is(submitErr, abort) {
		t.Fatal(submitErr)
	}
	current, err := inventory.Products.Find(ctx, db, item.ID)
	if err != nil || current.InventoryCount != 3 || current.LockVersion != item.LockVersion {
		t.Fatal(current, err)
	}
	idle := func(queue string) {
		t.Helper()
		if c, takeErr := sqlitejob.Take(ctx, db, queue); !errors.Is(takeErr, sql.ErrNoRows) {
			t.Fatal(c, takeErr)
		}
	}
	idle(string(Labels))
	if submitErr := submit(nil); submitErr != nil {
		t.Fatal(submitErr)
	}
	idle(string(Labels))
	var pending, dueMillis int64
	err = workers[0].QueryRowContext(ctx, "SELECT count(*), min(available_at) FROM grail_jobs_pending").Scan(&pending, &dueMillis)
	if err != nil || pending != 1 || dueMillis != due.UnixMilli()+1 {
		t.Fatal(pending, dueMillis, err)
	}
	// Advance eligibility, then expire successive leases without wall-clock waits.
	expire := func() {
		t.Helper()
		if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0"); err != nil {
			t.Fatal(err)
		}
	}
	expire()
	idle("unrelated")
	crashStockWorker(t, path, "claimed")
	idle(string(Labels))
	expire()
	stale := raceForStockJob(t, workers)
	var change StockChange
	if err := json.Unmarshal(stale.Payload, &change); err != nil || change != (StockChange{item.ID, 5, item.LockVersion + 1}) || stale.Attempt != 2 {
		t.Fatal(change, stale.Attempt, err)
	}
	// Rollback must restore the fenced claim along with the application data.
	printLabel := func(c sqlitejob.Claim, outcome error) error {
		_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
			if err := writeLabel(ctx, tx, c, change.Revision); err != nil {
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
	idle(string(Labels))
	var labels int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM printed").Scan(&labels); err != nil || labels != 1 {
		t.Fatal(labels, err)
	}
}

func raceForStockJob(t *testing.T, workers []*sql.DB) sqlitejob.Claim {
	t.Helper()
	type result struct {
		err   error
		claim sqlitejob.Claim
	}
	start := make(chan struct{})
	results := make(chan result, len(workers))
	for _, db := range workers {
		go func() {
			<-start
			c, err := sqlitejob.Take(t.Context(), db, string(Labels))
			results <- result{claim: c, err: err}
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
			defer testcases.Close(t, db)

			change := StockChange{ProductID: 7, Count: 9, Revision: 2}
			if err := Labels.Submit(ctx, db, change); err != nil {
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
			poll, registerErr := Labels.Handle(func(handler context.Context, _ int64, got StockChange) error {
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
			}).Poll(db)
			if registerErr != nil {
				t.Fatal(registerErr)
			}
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
			reprint, printErr := Labels.Handle(func(_ context.Context, _ int64, got StockChange) error {
				if got != change {
					return errors.New("changed payload")
				}
				printed++
				return nil
			}).Poll(db)
			if printErr != nil {
				t.Fatal(printErr)
			}
			worker.Queues = []job.Poll{reprint}
			if err := worker.Drain(ctx); err != nil || (mode == "release") != (printed == 1) {
				t.Fatal(err, printed)
			}
		})
	}
}

// A malformed label must park without delaying the next valid one.
func TestLabelWorkerFailures(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)

	var invalidID int64
	if scanErr := db.QueryRowContext(ctx, "INSERT INTO grail_jobs_pending(queue,payload) VALUES(?,?) RETURNING id", string(Labels), []byte(`{"product_id":`)).Scan(&invalidID); scanErr != nil {
		t.Fatal(scanErr)
	}
	if submitErr := Labels.Submit(ctx, db, StockChange{7, 9, 2}); submitErr != nil {
		t.Fatal(submitErr)
	}
	var events []report.Event
	ctx = report.WithSubscriber(ctx, "labels", func(_ context.Context, e report.Event) { events = append(events, e) })
	run, stop := context.WithCancel(ctx)
	defer stop()
	var printed []StockChange
	var printedID int64
	poll, registerErr := Labels.Handle(func(_ context.Context, id int64, label StockChange) error {
		printedID = id
		printed = append(printed, label)
		stop()
		return nil
	}).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	var failure error
	worker := job.Worker{Queues: []job.Poll{poll}, Interval: time.Hour, OnError: func(err error) { failure = err }}
	if runErr := worker.Run(run); runErr != nil {
		t.Fatal(runErr)
	}
	if _, ok := errors.AsType[*jsontext.SyntacticError](failure); !ok || !errors.Is(failure, job.ErrInvalidPayload) || !errors.Is(failure, job.ErrDeserialization) || len(events) != 1 {
		t.Fatal(failure, len(events))
	}
	if len(printed) != 1 || printed[0] != (StockChange{7, 9, 2}) {
		t.Fatal(printed)
	}
	e := events[0]
	if _, ok := errors.AsType[*jsontext.SyntacticError](e.Err); !ok || e.Source != "application.active_job" || e.Handled || e.Fields["job_id"] != fmt.Sprint(invalidID) || e.Fields["queue"] != string(Labels) || e.Fields["attempt"] != "1" {
		t.Fatal(e)
	}
	// Simulate an operator correcting the parked payload before retry.
	if _, execErr := db.ExecContext(ctx, `UPDATE grail_jobs_pending SET payload=? WHERE id=? AND failed_at IS NOT NULL`, []byte(`{"product_id":8,"count":1,"revision":3}`), invalidID); execErr != nil {
		t.Fatal(execErr)
	}
	failures, err := Labels.Failures(ctx, db, 0, 1)
	if err != nil || len(failures) != 1 || failures[0].JobID != invalidID {
		t.Fatal(failures, err)
	}
	if ok, err := Labels.Retry(ctx, db, failures[0].FailureID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := worker.Drain(ctx); err != nil || len(events) != 1 || printedID != invalidID || len(printed) != 2 || printed[1] != (StockChange{8, 1, 3}) {
		t.Fatal(err, len(events), printed)
	}
}

func BenchmarkLabelTransaction(b *testing.B) {
	for _, name := range []string{"manual", "typed", "global", "ordered"} {
		b.Run(name, func(b *testing.B) {
			ctx := b.Context()
			db, err := Open(ctx, filepath.Join(b.TempDir(), "shop.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer testcases.Close(b, db)
			if _, execErr := db.ExecContext(ctx, "CREATE TABLE printed(revision INTEGER NOT NULL)"); execErr != nil {
				b.Fatal(execErr)
			}
			handle := func(ctx context.Context, tx *sqlite.Tx, _ int64, change StockChange) error {
				_, execErr := tx.ExecContext(ctx, "INSERT INTO printed VALUES(?)", change.Revision)
				return execErr
			}
			poll, registerErr := Labels.HandleTx(handle).Poll(db)
			if registerErr != nil {
				b.Fatal(registerErr)
			}
			if name == "global" || name == "ordered" {
				var patterns []string
				if name == "ordered" {
					patterns = []string{"mail", "inventory.*", "reports"}
				}
				idle := func(context.Context, int64, int) error { return errors.New("wrong queue") }
				poll, err = queues.Select(db, patterns,
					queues.Runner[int]{Queue: "mail"}.Handle(idle),
					queues.Runner[StockChange]{Queue: Labels}.HandleTx(handle),
					queues.Runner[int]{Queue: "reports"}.Handle(idle))
				if err != nil {
					b.Fatal(err)
				}
			}
			for b.Loop() {
				if err := Labels.Submit(ctx, db, StockChange{1, 5, 2}); err != nil {
					b.Fatal(err)
				}
				if name != "manual" {
					if worked, err := poll(ctx); !worked || err != nil {
						b.Fatal(worked, err)
					}
					continue
				}
				c, err := sqlitejob.Take(ctx, db, string(Labels))
				if err != nil {
					b.Fatal(err)
				}
				var change StockChange
				if err := json.Unmarshal(c.Payload, &change); err != nil {
					b.Fatal(err)
				}
				if _, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) { return struct{}{}, writeLabel(ctx, tx, c, change.Revision) }); err != nil {
					b.Fatal(err)
				}
			}
			var printed, pending int
			if err := db.QueryRowContext(ctx, "SELECT count(*),(SELECT count(*) FROM grail_jobs_pending) FROM printed WHERE revision=2").Scan(&printed, &pending); err != nil || printed != b.N || pending != 0 {
				b.Fatal(printed, pending, err)
			}
		})
	}
}

// A rejected label must roll back the earlier stock write and broadcast.
// The caller can handle the error and still commit its outer transaction.
func TestLabelEnqueueRejection(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	item, err := (inventory.ProductInput{Name: "Tea", InventoryCount: 3}).Create(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(ctx, `CREATE TRIGGER reject_label BEFORE INSERT ON grail_jobs_pending
 BEGIN SELECT RAISE(ABORT,'label rejected'); END`); execErr != nil {
		t.Fatal(execErr)
	}
	stock := Stock{LabelAt: new(time.Time), OnChange: func(StockChange) { t.Error("published rolled back stock") }}
	_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
		if _, updateErr := stock.Update(ctx, tx, item, 5); updateErr == nil || !strings.Contains(updateErr.Error(), "label rejected") {
			t.Fatal(updateErr)
		}
		return struct{}{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := inventory.Products.Find(ctx, db, item.ID)
	if err != nil || saved.InventoryCount != item.InventoryCount || saved.LockVersion != item.LockVersion {
		t.Fatal(saved, err)
	}
	var total int
	if err := db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM grail_jobs_pending)+(SELECT count(*) FROM grail_cable_messages)").Scan(&total); err != nil || total != 0 {
		t.Fatal(total, err)
	}
}

func TestStockJobEvents(t *testing.T) {
	t.Parallel()
	db, err := Open(t.Context(), filepath.Join(t.TempDir(), "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	item, err := (inventory.ProductInput{Name: "Tea", InventoryCount: 3}).Create(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	stock := Stock{LabelAt: new(time.Time)}
	var output bytes.Buffer
	log := job.LogEvents(slog.New(slog.NewJSONHandler(&output, nil)))
	var events []job.Event
	var kinds []job.EventKind
	worker := job.WithObserver(t.Context(), func(ctx context.Context, e job.Event) {
		events = append(events, e)
		kinds = append(kinds, e.Kind)
		log(ctx, e)
	})
	ctx, err := job.WithEnvironment(worker, job.Environment{RequestID: "desk-7"})
	if err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("rollback")
	const count = 937241
	_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
		if _, updateErr := stock.Update(ctx, tx, item, count); updateErr != nil {
			return struct{}{}, updateErr
		}
		return struct{}{}, rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	offline := errors.New("private printer details")
	runner := queues.Runner[StockChange]{Queue: Labels, Rules: []queues.Rule[StockChange]{{Name: "printer", Attempts: 2, Match: func(e error) bool { return errors.Is(e, offline) }, Wait: job.Fixed(0, 0)}}}
	var tokens []string
	poll, registerErr := runner.Handle(func(ctx context.Context, id int64, change StockChange) error {
		if change.Count != count || job.CurrentEnvironment(ctx).RequestID != "desk-7" {
			t.Fatal(change)
		}
		var token string
		if err := db.QueryRowContext(ctx, "SELECT token FROM grail_jobs_pending WHERE id=?", id).Scan(&token); err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, token)
		if len(tokens) == 1 {
			return offline
		}
		return nil
	}).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if worked, err := poll(worker); worked || err != nil {
		t.Fatal("rollback", worked, err)
	}
	if _, err := stock.Update(ctx, db, item, count); err != nil {
		t.Fatal(err)
	}
	if worked, err := poll(worker); !worked || !errors.Is(err, offline) {
		t.Fatal(worked, err)
	}
	if worked, err := poll(worker); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if worked, err := poll(worker); worked || err != nil {
		t.Fatal("after completion", worked, err)
	}
	if !slices.Equal(kinds, []job.EventKind{job.Enqueue, job.Enqueue, job.Claim, job.Started, job.RetryScheduled, job.Claim, job.Started, job.Completed}) {
		t.Fatal(kinds)
	}
	retry := events[4]
	if !events[0].InTransaction || !events[1].InTransaction || !errtree.Exact(retry.Cause, offline) || retry.Rule != "printer" || retry.RetryQueue != string(Labels) || retry.Attempt != 1 || events[7].Attempt != 2 || events[7].JobID != retry.JobID {
		t.Fatal(events)
	}
	for _, secret := range append(tokens, offline.Error(), `"product_id"`, `"count":937241`) {
		if strings.Contains(output.String(), secret) {
			t.Fatal("private job data in logs")
		}
	}
	dec := json.NewDecoder(&output)
	for _, kind := range kinds {
		var line struct {
			Event   job.EventKind
			Request string `json:"request_id"`
		}
		if err := dec.Decode(&line); err != nil {
			t.Fatal(err)
		}
		want := "desk-7"
		if kind == job.Claim {
			want = ""
		}
		if line.Event != kind || line.Request != want {
			t.Fatal(line)
		}
	}
}
