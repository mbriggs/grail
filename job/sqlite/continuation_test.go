package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestContinuationSequence(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile("../testdata/continuation.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := continuationTrace(t); got != string(want) {
		t.Fatalf("continuation history\n%s\nwant\n%s", got, want)
	}
}

func continuationTrace(t *testing.T) string {
	t.Helper()
	db, other := openQueue(t)
	var output, trace strings.Builder
	var resumes, completed int
	ctx := job.WithObserver(t.Context(), func(ctx context.Context, e job.Event) {
		if e.Kind == job.ResumeScheduled {
			if e.Wait != 5*time.Second || e.RetryQueue != "probe" || e.Err != nil {
				t.Error(e)
			}
			resumes++
		} else if e.Kind == job.Completed {
			completed++
		}
		switch {
		case e.Kind == job.StepStarted:
			fmt.Fprintln(&trace, "start", e.Step, e.Resumed)
		case e.Kind == job.StepFinished:
			fmt.Fprintln(&trace, "end", e.Step, e.Reason != "")
		case e.Kind == job.StepSkipped:
			fmt.Fprintln(&trace, "skip", e.Step)
		case e.Kind == job.ContinuationInterrupted:
			fmt.Fprintln(&trace, "interrupt", e.Reason, e.Step, e.CompletedSteps)
		case e.Kind == job.ContinuationResumed:
			fmt.Fprintln(&trace, "resume", e.Step, e.CompletedSteps)
		}
	})
	r := Runner[int]{Queue: "probe", Attempts: 1, Resume: &ResumePolicy[int]{}}
	mustOK(t, r.Queue.Submit(ctx, sqlite.Wrap(db), 1))
	handle := func(ctx context.Context, id int64, _ int) error {
		e, ok := job.Current(ctx)
		if !ok || e.JobID != id || e.Attempt != e.Resumptions+1 {
			return errors.New("lost execution")
		}
		if e.Resumptions > 0 && (e.EnqueuedAt.IsZero() || e.ScheduledAt.Sub(e.EnqueuedAt) != 5*time.Second) {
			t.Fatal(e)
		}
		fmt.Fprintln(&output, "attempt", e.Resumptions)
		step := func(name string, isolated bool) error {
			return (job.Step{Name: name, Isolated: isolated}).Run(ctx, func() error { fmt.Fprintln(&output, name); return nil })
		}
		if err := step("start", false); err != nil {
			return err
		}
		if err := job.RunCursor(ctx, job.Step{Name: "scan"}, 0, func(c *job.Cursor[int]) error {
			fmt.Fprintln(&output, "scan", c.Value(), c.Resumed())
			if c.Value() == 0 {
				return c.Pause(1)
			}
			return nil
		}); err != nil {
			return err
		}
		if err := step("publish", true); err != nil {
			return err
		}
		return step("done", false)
	}
	for i, pool := range []*sql.DB{db, other, db, other, db} {
		expire(t, db)
		if worked, err := r.Handle(handle).mustPoll(t, pool)(ctx); worked != (i < 4) || err != nil {
			t.Fatal(i, worked, err)
		}
	}
	if resumes != 3 || completed != 1 {
		t.Fatal(resumes, completed)
	}

	return output.String() + trace.String()
}

func TestRailsContinuationSequence(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	got := continuationTrace(t)
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"), "-I"+filepath.Join(root, "activejob/lib"), "../testdata/continuation.rb")
	data, err := cmd.CombinedOutput()
	if err != nil || string(data) != got {
		t.Fatalf("Rails %s\nSQLite %s\n%v", data, got, err)
	}
}

func TestContinuationAtomicity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	_, err := db.ExecContext(ctx, "CREATE TABLE printed(page INTEGER PRIMARY KEY)")
	mustOK(t, err)
	const q Queue[int] = "print"
	id, err := StartBatch(ctx, sqlite.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "audit"}}, func(tx record.Tx, id job.BatchID) error {
		return q.EnqueueWith(ctx, tx, 7, job.Options{Batch: id, Concurrency: job.Concurrency{Key: "printer"}})
	})
	mustOK(t, err)
	r := Runner[int]{Queue: q, Attempts: 2, Resume: &ResumePolicy[int]{Wait: job.Fixed(0, 0)}}
	broken := errors.New("paper jam")
	calls := 0
	printPage := func(ctx context.Context, tx record.Tx, _ int64, total int) error {
		return job.RunCursor(ctx, job.Step{Name: "pages"}, 0, func(c *job.Cursor[int]) error {
			calls++
			page := c.Value()
			if _, execErr := tx.Exec(ctx, "INSERT INTO printed VALUES(?)", page); execErr != nil {
				return execErr
			}
			if calls == 2 {
				return errors.Join(c.Pause(page+1), broken)
			}
			if page+1 < total {
				return fmt.Errorf("next: %w", c.Pause(page+1))
			}
			return nil
		})
	}
	for attempt := 1; attempt <= 8; attempt++ {
		worked, pollTxErr := r.HandleTx(printPage).mustPoll(t, db)(ctx)
		if !worked || ((attempt == 2) != errors.Is(pollTxErr, broken)) || (attempt != 2 && pollTxErr != nil) {
			t.Fatal(attempt, worked, pollTxErr)
		}
		if attempt == 2 {
			expire(t, db)
		}
		var n int
		mustOK(t, other.QueryRowContext(ctx, "SELECT count(*) FROM printed").Scan(&n))
		if n != max(1, attempt-1) {
			t.Fatal(attempt, n)
		}
		if done, batchMaintenanceErr := (Dispatcher{}).BatchMaintenance(sqlite.Wrap(other))(ctx); done != (attempt == 8) || batchMaintenanceErr != nil {
			t.Fatal(attempt, done, batchMaintenanceErr)
		}
		db, other = other, db
	}
	b, err := jobadmin.Batch(ctx, sqlite.Wrap(db), id)
	if err != nil || b.Total != 1 || b.Completed != 1 || b.FinishedAt == nil || b.Failed != 0 {
		t.Fatal(b, err)
	}
	if n, err := Queue[int]("audit").clearReady(ctx, db); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestContinuationShutdown(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "print"
	mustOK(t, q.Submit(ctx, sqlite.Wrap(db), 7))
	parent, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	r := Runner[int]{Queue: q, Attempts: 1, Resume: &ResumePolicy[int]{Wait: job.Fixed(0, 0)}}
	calls := 0
	handle := func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
		return job.RunCursor(ctx, job.Step{Name: "page"}, int64(0), func(c *job.Cursor[int64]) error {
			calls++
			if !c.Resumed() {
				stop()
				return c.Set(9007199254740993)
			}
			if c.Value() != 9007199254740993 {
				return errors.New("cursor mismatch")
			}
			return nil
		})
	}
	w := job.Worker{Queues: []job.Poll{r.HandleTx(handle).mustPoll(t, db)}, OnError: func(err error) { t.Error(err); stop() }}
	mustOK(t, w.Run(parent))
	if calls != 1 {
		t.Fatal(calls)
	}
	if ok, err := r.HandleTx(handle).mustPoll(t, other)(ctx); err != nil || !ok || calls != 2 {
		t.Fatal(ok, err, calls)
	}
}

func TestContinuationLimits(t *testing.T) {
	t.Parallel()
	var resumes []job.Event
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) {
		if e.Kind == job.ResumeScheduled {
			resumes = append(resumes, e)
		}
	})
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "print"
	mustOK(t, q.Submit(ctx, records, 7))
	priority := int32(-99)
	r := Runner[int]{Queue: q, Attempts: 1, Resume: &ResumePolicy[int]{MaxResumptions: 1, Queue: "resume", Priority: &priority, Wait: job.Fixed(0, 0)}}
	broken := errors.New("lost connection")
	handle := func(ctx context.Context, _ int64, _ int) error {
		return job.RunCursor(ctx, job.Step{Name: "pages"}, 0, func(c *job.Cursor[int]) error {
			if c.Resumed() {
				e, _ := job.Current(ctx)
				if c.Value() != 1 || e.Priority != priority || e.Queue != "resume" {
					t.Fatal(e, c.Value())
				}
				return c.Pause(2)
			}
			if err := c.Set(1); err != nil {
				return err
			}
			return broken
		})
	}
	if ok, err := r.Handle(handle).mustPoll(t, db)(ctx); !ok || err != nil {
		t.Errorf("committed resume: %v %v", ok, err)
	}
	if len(resumes) != 1 || !errors.Is(resumes[0].Cause, broken) || resumes[0].Err != nil || resumes[0].RetryQueue != "resume" {
		t.Fatal(resumes)
	}
	r.Queue = "resume"
	if ok, err := r.Handle(handle).mustPoll(t, other)(ctx); !ok || !errors.Is(err, job.ErrResumeLimit) {
		t.Fatal(ok, err)
	}
	fs, err := r.Queue.Failures(ctx, records, 0, 1)
	if err != nil || len(fs) != 1 || fs[0].Attempts != 2 {
		t.Fatal(fs, err)
	}
	if ok, err := r.Queue.Retry(ctx, records, fs[0].FailureID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := r.Queue.Handle(func(context.Context, int64, int) error { t.Fatal("lost checkpoint"); return nil }).mustPoll(t, db)(ctx); !ok || !errors.Is(err, job.ErrInvalidStep) {
		t.Fatal(ok, err)
	}
}

func TestCheckpointFencing(t *testing.T) {
	t.Parallel()
	var last job.Event
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) { last = e })
	db, other := openQueue(t)
	r := Runner[int]{Queue: "scan", Resume: &ResumePolicy[int]{Wait: job.Fixed(0, 0)}}
	mustOK(t, r.Queue.Submit(ctx, sqlite.Wrap(db), 1))
	_, err := db.ExecContext(ctx, `CREATE TABLE copied(page INTEGER PRIMARY KEY);
 CREATE TRIGGER reject_checkpoint BEFORE UPDATE OF continuation ON grail_jobs_pending
 BEGIN SELECT RAISE(ABORT,'checkpoint refused'); END`)
	mustOK(t, err)
	ok, err := r.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
		return job.RunCursor(ctx, job.Step{Name: "pages"}, 0, func(c *job.Cursor[int]) error {
			if _, execErr := tx.Exec(ctx, "INSERT INTO copied VALUES(0)"); execErr != nil {
				return execErr
			}
			return c.Pause(1)
		})
	}).mustPoll(t, db)(ctx)
	if !ok || err == nil || !strings.Contains(err.Error(), "checkpoint refused") {
		t.Fatal(ok, err)
	}
	if last.Kind != job.Interrupted || last.Err == nil || !strings.Contains(last.Err.Error(), "checkpoint refused") {
		t.Fatal(last)
	}
	ctx = job.WithObserver(ctx, nil)
	var copied, leased, advanced int
	mustOK(t, other.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM copied),count(token),count(continuation) FROM grail_jobs_pending").Scan(&copied, &leased, &advanced))
	if copied != 0 || leased != 1 || advanced != 0 {
		t.Fatal(copied, leased, advanced)
	}
	_, err = other.ExecContext(ctx, "DROP TRIGGER reject_checkpoint")
	mustOK(t, err)
	expireContext(t, ctx, other)
	// Another owner saves page 2 before the expired owner tries to save page 1.
	page := func(next int) func(context.Context, int64, int) error {
		return func(ctx context.Context, _ int64, _ int) error {
			return job.RunCursor(ctx, job.Step{Name: "pages"}, 0, func(c *job.Cursor[int]) error {
				if next == 0 {
					if !c.Resumed() || c.Value() != 2 {
						return errors.New("stale cursor won")
					}
					return nil
				}
				if c.Resumed() {
					return errors.New("unexpected cursor")
				}
				return c.Pause(next)
			})
		}
	}
	ok, err = r.Handle(func(ctx context.Context, id int64, v int) error {
		expireContext(t, ctx, other)
		if ran, pollErr := r.Handle(page(2)).mustPoll(t, other)(ctx); pollErr != nil {
			return fmt.Errorf("replacement claim: %w", pollErr)
		} else if !ran {
			return errors.New("replacement claim did not run")
		}
		return page(1)(ctx, id, v)
	}).mustPoll(t, db)(ctx)
	if !ok || !errors.Is(err, job.ErrClaimLost) {
		t.Fatal(ok, err)
	}
	if ok, err := r.Handle(page(0)).mustPoll(t, other)(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestCheckpointGraceExpiry(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	r := Runner[int]{Queue: "scan", Attempts: 1, Resume: &ResumePolicy[int]{}}
	mustOK(t, r.Queue.Submit(ctx, sqlite.Wrap(db), 1))
	parent, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	handler := func(ctx context.Context, _ int64, _ int) error {
		return job.RunCursor(ctx, job.Step{Name: "pages"}, 0, func(c *job.Cursor[int]) error {
			if err := c.Set(7); err != nil {
				return err
			}
			stop()
			<-ctx.Done()
			return ctx.Err()
		})
	}
	w := job.Worker{Queues: []job.Poll{r.Handle(handler).mustPoll(t, db)}, Grace: time.Millisecond, OnError: func(err error) { t.Error(err) }}
	mustOK(t, w.Run(parent))
	ok, err := r.Handle(func(ctx context.Context, _ int64, _ int) error {
		return job.RunCursor(ctx, job.Step{Name: "pages"}, 0, func(c *job.Cursor[int]) error {
			e, _ := job.Current(ctx)
			if e.Attempt != 1 || e.Resumptions != 0 || !c.Resumed() || c.Value() != 7 {
				return errors.New("grace expiry lost progress or charged an attempt")
			}
			return nil
		})
	}).mustPoll(t, other)(ctx)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
}
