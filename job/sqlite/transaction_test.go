package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestTransactionalDelivery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"commit", "retry", "panic", "cancel after work", "lost", "rollback failure", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			db, other := openQueue(t)
			const q Queue[int] = "labels"
			if _, err := db.ExecContext(ctx, "CREATE TABLE printed(revision INTEGER)"); err != nil {
				t.Fatal(err)
			}
			work, cancel := context.WithCancel(ctx)
			defer cancel()
			var calls, commits, rollbacks int
			failure := errors.New("printer")
			handle := func(ctx context.Context, tx record.Tx, id int64, revision int) error {
				calls++
				if id <= 0 || revision != 2 {
					t.Errorf("job %d revision %d", id, revision)
				}
				if err := record.AfterCommit(tx, func() { commits++ }); err != nil {
					return err
				}
				if err := record.AfterRollback(tx, func() { rollbacks++ }); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "INSERT INTO printed VALUES(?)", revision); err != nil {
					return err
				}
				switch mode {
				case "cancel after work":
					cancel()
				case "retry":
					return failure
				case "panic":
					panic(failure)
				case "lost":
					_, err := tx.Exec(ctx, "UPDATE grail_jobs_pending SET available_at=0")
					return err
				case "rollback failure":
					if _, err := tx.Exec(ctx, "ROLLBACK"); err != nil {
						return err
					}
					return failure
				}
				return nil
			}
			q.HandleTx(nil).checkInvalid(t, db)
			q.HandleTx(handle).checkInvalid(t, nil)
			Queue[int]("").HandleTx(handle).checkInvalid(t, db)
			poll := q.HandleTx(handle).mustPoll(t, db)
			if worked, err := poll(work); worked || err != nil {
				t.Fatal(worked, err)
			}
			if mode == "malformed" {
				if err := Queue[string](q).Submit(ctx, sqlite.Wrap(other), "bad"); err != nil {
					t.Fatal(err)
				}
			} else if err := q.Submit(ctx, sqlite.Wrap(other), 2); err != nil {
				t.Fatal(err)
			}
			worked, err := poll(work)
			var printed, pending, leased, parked int
			if e := other.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM printed),count(*),count(token),count(failed_at) FROM grail_jobs_pending`).Scan(&printed, &pending, &leased, &parked); e != nil {
				t.Fatal(e)
			}
			if !worked {
				t.Fatal(err)
			}
			if mode == "commit" {
				if err != nil || calls != 1 || commits != 1 || rollbacks != 0 || printed != 1 || pending != 0 {
					t.Fatal(err, calls, commits, rollbacks, printed, pending)
				}
				return
			}
			a := jobrun.Attempt(err)
			storage := mode == "cancel after work" || mode == "lost" || mode == "rollback failure"
			if a == nil || a.Recorded == storage || printed != 0 || pending != 1 || (leased == 1) != storage || (parked == 1) != (mode == "malformed") || commits != 0 {
				t.Fatal(err, printed, pending, leased, parked, commits)
			}
			if mode == "malformed" {
				if calls != 0 || !errors.Is(err, jobrun.ErrInvalidPayload) {
					t.Fatal(calls, err)
				}
				return
			}
			if mode == "cancel after work" && (rollbacks != 1 || !errors.Is(err, context.Canceled)) {
				t.Fatal(rollbacks, err)
			}
			if calls != 1 || (!storage && rollbacks != 1) {
				t.Fatal(calls, rollbacks)
			}
			if mode == "rollback failure" {
				var rollback *record.RollbackError
				if !errors.As(err, &rollback) || !errors.Is(rollback.OpErr, failure) || errors.Is(err, failure) || rollback.RollbackErr == nil {
					t.Fatal(err)
				}
			}
			if mode == "lost" && !errors.Is(err, jobrun.ErrClaimLost) || mode == "retry" && !errors.Is(err, failure) {
				t.Fatal(err)
			}
		})
	}
}

// The label insert and acknowledgement both succeed before SQLite checks
// the foreign key. Only the original claim may survive the rejected commit.
func TestRejectedLabelCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "labels"
	if _, err := db.ExecContext(ctx, `
		PRAGMA foreign_keys=ON;
		CREATE TABLE stock(revision INTEGER PRIMARY KEY);
		CREATE TABLE printed(job INTEGER PRIMARY KEY, revision INTEGER
			REFERENCES stock(revision) DEFERRABLE INITIALLY DEFERRED);`); err != nil {
		t.Fatal(err)
	}
	if err := q.Submit(ctx, sqlite.Wrap(other), 2); err != nil {
		t.Fatal(err)
	}
	var commits, rollbacks, inserts int
	poll := q.HandleTx(func(ctx context.Context, tx record.Tx, id int64, revision int) error {
		if err := record.AfterCommit(tx, func() { commits++ }); err != nil {
			return err
		}
		if err := record.AfterRollback(tx, func() { rollbacks++ }); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO printed VALUES(?,?)", id, revision); err != nil {
			return err
		}
		inserts++
		return nil
	}).mustPoll(t, db)
	worked, err := poll(ctx)
	a := jobrun.Attempt(err)
	const foreignKeyConstraint = 787 // SQLITE_CONSTRAINT_FOREIGNKEY
	var constraint interface{ Code() int }
	if !worked || a == nil || a.Recorded || !errors.As(err, &constraint) || constraint.Code() != foreignKeyConstraint {
		t.Fatalf("expected deferred foreign key rejection, got worked=%v err=%v", worked, err)
	}
	var id int64
	if err := other.QueryRowContext(ctx, `SELECT id FROM grail_jobs_pending
		WHERE attempts=1 AND token IS NOT NULL AND last_error IS NULL
		AND failed_at IS NULL AND NOT EXISTS (SELECT 1 FROM printed)`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if inserts != 1 || commits != 0 || rollbacks != 1 {
		t.Fatal(inserts, commits, rollbacks)
	}
	if _, err := other.ExecContext(ctx, "INSERT INTO stock VALUES(2)"); err != nil {
		t.Fatal(err)
	}
	if worked, err := poll(ctx); worked || err != nil {
		t.Fatal("premature redelivery", worked, err)
	}
	expire(t, other)
	if worked, err := poll(ctx); !worked || err != nil {
		t.Fatal("redelivery", worked, err)
	}
	var printed, pending int
	if err := other.QueryRowContext(ctx, `SELECT count(*), (SELECT count(*) FROM grail_jobs_pending)
		FROM printed WHERE job=? AND revision=2`, id).Scan(&printed, &pending); err != nil {
		t.Fatal(err)
	}
	if printed != 1 || pending != 0 || inserts != 2 || commits != 1 || rollbacks != 1 {
		t.Fatal(printed, pending, inserts, commits, rollbacks)
	}
}

func TestWorkerPolicyAndMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "policy.db")
	migrations := migrate.Runner{SQLitePath: path, Sources: []fs.FS{Migrations()}}
	if err := migrations.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	records := sqlite.Wrap(db)
	const queue Queue[int] = "labels"
	mustOK(t, queue.Submit(ctx, records, 42))
	page := Runner[int]{Queue: queue, Resume: &ResumePolicy[int]{Wait: job.Fixed(0, 0)}}
	if worked, pollErr := page.Handle(func(ctx context.Context, _ int64, _ int) error {
		return job.RunCursor(ctx, job.Step{Name: "page"}, 0, func(c *job.Cursor[int]) error { return c.Pause(1) })
	}).mustPoll(t, db)(ctx); !worked || pollErr != nil {
		t.Fatal(worked, pollErr)
	}
	mustOK(t, migrations.To(ctx, 9))
	mustOK(t, migrations.Migrate(ctx))
	var unknown bool
	mustOK(t, db.QueryRowContext(ctx, "SELECT enqueued_at IS NULL AND scheduled_at IS NULL FROM grail_jobs_pending").Scan(&unknown))
	if !unknown {
		t.Fatal("upgrade invented submission times")
	}
	if toErr := migrations.To(ctx, 8); toErr == nil || !strings.Contains(toErr.Error(), "CHECK constraint failed") {
		t.Fatal("rollback dropped cursor", toErr)
	}
	if n, clearReadyErr := queue.clearReady(ctx, db); clearReadyErr != nil || n != 1 {
		t.Fatal(n, clearReadyErr)
	}
	mustOK(t, migrations.Migrate(ctx))
	_, err = StartBatch(ctx, records, BatchOptions{}, nil)
	mustOK(t, err)
	if toErr := migrations.To(ctx, 7); toErr == nil || !strings.Contains(toErr.Error(), "CHECK constraint failed") {
		t.Fatal("rollback dropped batch", toErr)
	}
	if n, clearBatchesErr := jobadmin.ClearBatches(ctx, records, time.Now().Add(time.Hour), 1); clearBatchesErr != nil || n != 1 {
		t.Fatal(n, clearBatchesErr)
	}
	mustOK(t, migrations.Migrate(ctx))
	daily := Scheduler{Static: []Task{scheduleTask(t, "daily", "@daily", 9, job.Options{})}}
	mustOK(t, daily.Sync(ctx, records))
	if toErr := migrations.To(ctx, 6); toErr == nil || !strings.Contains(toErr.Error(), "CHECK constraint failed") {
		t.Fatal("rollback dropped task", toErr)
	}
	mustOK(t, migrations.Migrate(ctx))
	setDue(t, db, time.Unix(0, 0))
	tick(t, daily, db, 1)
	mustOK(t, (Scheduler{Static: []Task{}}).Sync(ctx, records))
	if toErr := migrations.To(ctx, 6); toErr == nil || !strings.Contains(toErr.Error(), "CHECK constraint failed") {
		t.Fatal("rollback dropped marker", toErr)
	}
	if n, clearReadyErr := Queue[int]("reports").clearReady(ctx, db); clearReadyErr != nil || n != 1 {
		t.Fatal(n, clearReadyErr)
	}
	if n, clearRecurringErr := jobadmin.ClearRecurring(ctx, records, time.Now(), 1); clearRecurringErr != nil || n != 1 {
		t.Fatal(n, clearRecurringErr)
	}
	mustOK(t, migrations.Migrate(ctx))
	if submitErr := queue.Submit(ctx, records, 1); submitErr != nil {
		t.Fatal(submitErr)
	}
	failure := errors.New("label offline")
	handle := func(context.Context, record.Tx, int64, int) error { return failure }
	runner := Runner[int]{Queue: queue, Attempts: 2, Wait: time.Hour}
	poll := runner.HandleTx(handle).mustPoll(t, db)
	for attempt := 1; attempt <= 2; attempt++ {
		if worked, pollErr := poll(ctx); !worked || !errors.Is(pollErr, failure) {
			t.Fatal(worked, pollErr)
		}
		if attempt == 1 {
			var wait int64
			if scanErr := db.QueryRowContext(ctx, "SELECT available_at-CAST(unixepoch('subsec')*1000 AS INTEGER) FROM grail_jobs_pending").Scan(&wait); scanErr != nil || wait <= 0 || wait > 3600000 {
				t.Fatal(wait, scanErr)
			}
			expire(t, db)
		}
	}
	mustOK(t, queue.Submit(ctx, records, 18))
	named := Runner[int]{Queue: queue, Rules: []Rule[int]{{Name: "printer", Match: func(err error) bool { return errors.Is(err, failure) }, Wait: job.Fixed(0, 0)}}}
	if worked, pollTxErr := named.HandleTx(handle).mustPoll(t, db)(ctx); !worked || !errors.Is(pollTxErr, failure) {
		t.Fatal(worked, pollTxErr)
	}
	if toErr := migrations.To(ctx, 5); toErr == nil || !strings.Contains(toErr.Error(), "CHECK constraint failed") {
		t.Fatal("rollback dropped retry counters", toErr)
	}
	mustOK(t, migrations.Migrate(ctx))
	if n, clearReadyErr := queue.clearReady(ctx, db); clearReadyErr != nil || n != 1 {
		t.Fatal(n, clearReadyErr)
	}
	if submitErr := queue.SubmitWith(ctx, records, 19, job.Options{Concurrency: job.Concurrency{Key: "sku"}}); submitErr != nil {
		t.Fatal(submitErr)
	}
	if toErr := migrations.To(ctx, 4); toErr == nil || !strings.Contains(toErr.Error(), "CHECK constraint failed") {
		t.Fatal("rollback dropped concurrency", toErr)
	}
	if migrateErr := migrations.Migrate(ctx); migrateErr != nil {
		t.Fatal(migrateErr)
	}
	if n, clearReadyErr := queue.clearReady(ctx, db); clearReadyErr != nil || n != 1 {
		t.Fatal(n, clearReadyErr)
	}
	if submitErr := queue.SubmitWith(ctx, records, 20, job.Options{Priority: -1}); submitErr != nil {
		t.Fatal(submitErr)
	}
	if toErr := migrations.To(ctx, 3); toErr == nil || !strings.Contains(toErr.Error(), "CHECK constraint failed") {
		t.Fatal("rollback dropped priority", toErr)
	}
	var priority int
	if scanErr := db.QueryRowContext(ctx, "SELECT priority FROM grail_jobs_pending WHERE failed_at IS NULL").Scan(&priority); scanErr != nil || priority != -1 {
		t.Fatal(priority, scanErr)
	}
	if migrateErr := migrations.Migrate(ctx); migrateErr != nil {
		t.Fatal(migrateErr)
	}
	if n, clearReadyErr := queue.clearReady(ctx, db); clearReadyErr != nil || n != 1 {
		t.Fatal(n, clearReadyErr)
	}
	if pauseErr := queue.Pause(ctx, records); pauseErr != nil {
		t.Fatal(pauseErr)
	}
	if toErr := migrations.To(ctx, 1); toErr == nil || !strings.Contains(toErr.Error(), "CHECK constraint failed") {
		t.Fatal("rollback resumed queue", toErr)
	}
	if resumeErr := queue.Resume(ctx, records); resumeErr != nil {
		t.Fatal(resumeErr)
	}
	if toErr := migrations.To(ctx, 0); toErr == nil || !strings.Contains(toErr.Error(), "CHECK constraint failed") {
		t.Fatal("rollback must protect the parked job", toErr)
	}
	if migrateErr := migrations.Migrate(ctx); migrateErr != nil {
		t.Fatal(migrateErr)
	}
	failures, err := queue.Failures(ctx, records, 0, 1)
	if err != nil || len(failures) != 1 || failures[0].Attempts != 2 {
		t.Fatal(failures, err)
	}
	if ok, err := queue.Retry(ctx, records, failures[0].FailureID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if worked, err := queue.Handle(func(context.Context, int64, int) error { return nil }).mustPoll(t, db)(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if err := migrations.To(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := queue.Submit(ctx, records, 2); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidPollers(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	for _, r := range []Runner[int]{{Queue: "q", Attempts: -1}, {Queue: "q", Wait: -1}} {
		for _, h := range []Handler{
			r.Handle(func(context.Context, int64, int) error { return nil }),
			r.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }),
		} {
			poll, err := h.Poll(sqlite.Wrap(db))
			w := job.Worker{Queues: []job.Poll{poll}}
			if err == nil || poll != nil || w.Drain(t.Context()) == nil {
				t.Fatalf("accepted invalid runner %+v", r)
			}
		}
	}
}
