package job

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// Wrapping a pause inside the step, outside it, or at both boundaries
// preserves its meaning. A second failure must still abort the page.
func TestPauseBoundaries(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 1<<5)
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, "CREATE TABLE pages (id int PRIMARY KEY)")
	check(t, err)
	failure := errors.New("page failed")
	for mask := 0; mask < 32; mask++ {
		runCase(fmt.Sprintf("%05b", mask), func(t *testing.T) {
			ctx, events := captureEvents(t)
			tx, err := db.Begin(ctx)
			check(t, err)
			defer testdb.RollbackContext(ctx, t, tx)
			const q Queue[int] = "pages"
			check(t, q.Enqueue(ctx, pg.WrapTx(tx), 1))
			runner := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{Wait: Fixed(0, 0)}}
			worked, err := pollOne(ctx, tx, runner.HandleTx(func(ctx context.Context, work record.Tx, _ int64, _ int) error {
				runCursorErr := RunCursor(ctx, Step{Name: "copy"}, 1, func(c *Cursor[int]) error {
					if _, execErr := work.Exec(ctx, "INSERT INTO pages VALUES(1)"); execErr != nil {
						return execErr
					}
					pause := c.Pause(2)
					if mask&1 != 0 {
						pause = fmt.Errorf("cursor: %w", pause)
					}
					if mask&8 != 0 {
						pause = errors.Join(pause, nil)
					}
					return pause
				})
				if mask&2 != 0 {
					runCursorErr = fmt.Errorf("handler: %w", runCursorErr)
				}
				if mask&16 != 0 {
					runCursorErr = errors.Join(nil, runCursorErr)
				}
				if mask&4 != 0 {
					return errors.Join(runCursorErr, failure)
				}
				return runCursorErr
			}))
			var rows int
			var progress bool
			check(t, tx.QueryRow(ctx, "SELECT (SELECT count(*) FROM pages),continuation <> '{}' FROM grail_jobs.pending").Scan(&rows, &progress))
			if mask&4 != 0 {
				if !worked || !errors.Is(err, failure) || rows != 0 || progress {
					t.Fatal(worked, err, rows, progress)
				}
				return
			}
			if !worked || err != nil || rows != 1 || !progress {
				t.Fatal(worked, err, rows, progress)
			}
			finished := false
			for _, e := range *events {
				if e.Kind != StepFinished {
					continue
				}
				finished = true
				if e.Cause != nil || e.Reason != "pause" {
					t.Fatal(e)
				}
			}
			if !finished {
				t.Fatal("missing StepFinished")
			}
		})
	}
}

type cyclicJobError struct{}

func (*cyclicJobError) Error() string   { return "cycle" }
func (e *cyclicJobError) Unwrap() error { return e }

func TestJobErrorBoundaries(t *testing.T) {
	t.Parallel()
	cycle := new(cyclicJobError)
	if errtree.Only(cycle, errYield) || jobrun.Attempt(cycle) != nil {
		t.Error("cycle classified")
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errGraceExpired)
	single := func(e error) error { return fmt.Errorf("handler: %w", errors.Join(nil, e)) }
	if !graceInterrupted(ctx, single(context.Canceled)) {
		t.Error("shutdown counted as failure")
	}
	cause := jobrun.Finish(ctx, errors.New("handled"), nil, false, false)
	outer := jobrun.Finish(ctx, cause, errors.New("failed acknowledgement"), false, false)
	if got := jobrun.Attempt(single(outer)); got == nil || got.Recorded {
		t.Fatal("nested retry masked a failed acknowledgement")
	}
	if jobrun.Attempt(single(cause)) == nil {
		t.Error("attempt reported twice")
	}
	if jobrun.Attempt(errors.Join(cause, errors.New("additional failure"))) != nil {
		t.Error("independent error suppressed")
	}
}

// A deliberate pause is control flow. It should not look like a failed
// operation to instrumentation, backoff, or a worker reading parked jobs.
func TestPauseVisibility(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 2)
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	for _, mode := range []string{"external", "transactional"} {
		runCase(mode, func(t *testing.T) {
			q := Queue[int](mode)
			check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
			var hooks, waits int
			r := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{MaxResumptions: 1, Wait: func(_ int, cause error) time.Duration {
				waits++
				if cause != nil {
					t.Errorf("pause delay saw %v", cause)
				}
				return 0
			}}, AroundPerform: func(ctx context.Context, _ record.Tx, _ *int, next Next) error {
				hooks++
				err := next(ctx)
				if err != nil {
					t.Errorf("hook saw %v", err)
				}
				return err
			}}
			pause := func(ctx context.Context, _ int64, _ int) error {
				return RunCursor(ctx, Step{Name: "page"}, 0, func(c *Cursor[int]) error {
					return fmt.Errorf("wrapped: %w", c.Pause(c.Value()+1))
				})
			}
			run := func() (bool, error) {
				if mode == "external" {
					return pollOne(ctx, db, r.Handle(pause))
				}
				return pollOne(ctx, db, r.HandleTx(func(ctx context.Context, _ record.Tx, id int64, v int) error { return pause(ctx, id, v) }))
			}
			if worked, err := run(); !worked || err != nil {
				t.Fatal(worked, err)
			}
			if worked, err := run(); !worked || !errors.Is(err, ErrResumeLimit) || errors.Is(err, errYield) {
				t.Errorf("limit: %t, %v", worked, err)
			}
			failures, err := q.Failures(ctx, pg.Wrap(db), 0, 10)
			check(t, err)
			if len(failures) != 1 || failures[0].LastError != ErrResumeLimit.Error() || hooks != 2 || waits != 1 {
				t.Fatal(failures, hooks, waits)
			}
		})
	}
}
