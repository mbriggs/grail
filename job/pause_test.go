package job

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
)

// Wrapping a pause inside the step, outside it, or at both boundaries
// preserves its meaning. A second failure must still abort the page.
func TestPauseBoundaries(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, "CREATE TABLE pages (id int PRIMARY KEY)")
	check(t, err)
	failure := errors.New("page failed")
	for mask := 0; mask < 32; mask++ {
		t.Run(fmt.Sprintf("%05b", mask), func(t *testing.T) {
			tx, err := db.Begin(ctx)
			check(t, err)
			defer tx.Rollback(context.Background())
			ctx, events := captureEvents(t)
			const q Queue[int] = "pages"
			check(t, q.Enqueue(ctx, tx, 1))
			runner := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{Wait: Fixed(0, 0)}}
			worked, err := runner.WorkOneTx(ctx, tx, func(ctx context.Context, work pgx.Tx, _ int64, _ int) error {
				err := RunCursor(ctx, Step{Name: "copy"}, 1, func(c *Cursor[int]) error {
					if _, err := work.Exec(ctx, "INSERT INTO pages VALUES(1)"); err != nil {
						return err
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
					err = fmt.Errorf("handler: %w", err)
				}
				if mask&16 != 0 {
					err = errors.Join(nil, err)
				}
				if mask&4 != 0 {
					return errors.Join(err, failure)
				}
				return err
			})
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
				if e.Cause != nil || e.Continuation.Reason != PauseRequested {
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
	cycle := new(cyclicJobError)
	if wrappedOnly(cycle, errYield) || isAttemptError(cycle) {
		t.Error("cycle classified")
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errGraceExpired)
	single := func(e error) error { return fmt.Errorf("handler: %w", errors.Join(nil, e)) }
	if !graceInterrupted(ctx, single(context.Canceled)) {
		t.Error("shutdown counted as failure")
	}
	cause := &attemptError{errors.New("handled")}
	if !isAttemptError(single(cause)) {
		t.Error("attempt reported twice")
	}
	if isAttemptError(errors.Join(cause, errors.New("additional failure"))) {
		t.Error("independent error suppressed")
	}
}
