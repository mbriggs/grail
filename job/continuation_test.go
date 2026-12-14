package job

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
	"grail/migrate"
)

func TestStepValidation(t *testing.T) {
	t.Parallel()
	ok := func() error { return nil }
	for _, tc := range []struct {
		name, state string
		run         func(context.Context) error
	}{
		{"duplicate", "{}", func(ctx context.Context) error {
			s := Step{Name: "one"}
			if err := s.Run(ctx, ok); err != nil {
				return err
			}
			return s.Run(ctx, ok)
		}},
		{"nested", "{}", func(ctx context.Context) error {
			return (Step{Name: "outer"}).Run(ctx, func() error { return (Step{Name: "inner"}).Run(ctx, ok) })
		}},
		{"reordered", `{"completed":["first"]}`, func(ctx context.Context) error { return (Step{Name: "second"}).Run(ctx, ok) }},
		{"renamed", `{"current":"one"}`, func(ctx context.Context) error { return (Step{Name: "changed"}).Run(ctx, ok) }},
		{"no cursor", `{"current":"one","cursor":1}`, func(ctx context.Context) error { return (Step{Name: "one"}).Run(ctx, ok) }},
		{"missing", `{"completed":["first"]}`, func(ctx context.Context) error { return nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadContinuation([]byte(tc.state))
			check(t, err)
			ctx := context.WithValue(t.Context(), continuationKey{}, c)
			a := attemptResult{ctx: ctx}
			err = (&ResumePolicy[int]{}).finish(&a, c, false, tc.run(ctx))
			if !errors.Is(err, ErrInvalidStep) {
				t.Fatal(err)
			}
		})
	}
}

func runContinuationSequence(t *testing.T) (string, []Event) {
	t.Helper()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "probe"
	r := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{Wait: Fixed(0, 0)}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, 1) }))
	var out strings.Builder
	handle := func(ctx context.Context, _ int64, _ int) error {
		e, _ := Current(ctx)
		fmt.Fprintln(&out, "attempt", e.Resumptions)
		printStep := func(name string, isolated bool) error {
			return (Step{Name: name, Isolated: isolated}).Run(ctx, func() error { fmt.Fprintln(&out, name); return nil })
		}
		if err := printStep("start", false); err != nil {
			return err
		}
		if err := RunCursor(ctx, Step{Name: "scan"}, 0, func(c *Cursor[int]) error {
			fmt.Fprintln(&out, "scan", c.Value(), c.Resumed())
			if c.Value() == 0 {
				return c.Pause(1)
			}
			return nil
		}); err != nil {
			return err
		}
		if err := printStep("publish", true); err != nil {
			return err
		}
		return printStep("done", false)
	}
	for i := 0; i < 5; i++ {
		worked, err := r.PerformOne(ctx, db, handle)
		check(t, err)
		if !worked {
			break
		}
	}
	checkKinds(t, *events, Enqueue,
		Claim, Started, StepStarted, StepFinished, StepStarted, ContinuationInterrupted, StepFinished, ResumeScheduled,
		Claim, Started, ContinuationResumed, StepSkipped, StepStarted, StepFinished, ContinuationInterrupted, ResumeScheduled,
		Claim, Started, ContinuationResumed, StepSkipped, StepSkipped, StepStarted, StepFinished, ContinuationInterrupted, ResumeScheduled,
		Claim, Started, ContinuationResumed, StepSkipped, StepSkipped, StepSkipped, StepStarted, StepFinished, Completed)
	for _, e := range *events {
		if e.Kind == StepFinished && (e.Duration <= 0 || e.Cause != nil) {
			t.Fatal(e)
		}
		if e.Continuation != nil && e.InTransaction {
			t.Fatal(e)
		}
	}
	const want = "attempt 0\nstart\nscan 0 false\nattempt 1\nscan 1 true\nattempt 2\npublish\nattempt 3\ndone\n"
	if out.String() != want {
		t.Fatal(out.String())
	}
	return out.String(), *events
}

func TestContinuationSequence(t *testing.T) {
	t.Parallel()
	runContinuationSequence(t)
}

func TestRailsContinuationSequence(t *testing.T) {
	t.Parallel()
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT to run the live comparison")
	}
	base, events := runContinuationSequence(t)
	var out strings.Builder
	out.WriteString(base)
	// Append the same notification trace to both runs. Rails reports
	// interruption before the interrupted step finishes unwinding.
	for _, e := range events {
		if info := e.Continuation; info != nil {
			switch e.Kind {
			case StepStarted:
				fmt.Fprintln(&out, "start", info.Step, info.Resumed)
			case StepFinished:
				fmt.Fprintln(&out, "end", info.Step, info.Reason != "")
			case StepSkipped:
				fmt.Fprintln(&out, "skip", info.Step)
			case ContinuationInterrupted:
				fmt.Fprintln(&out, "interrupt", info.Reason, info.Step, info.CompletedSteps)
			case ContinuationResumed:
				fmt.Fprintln(&out, "resume", info.Step, info.CompletedSteps)
			}
		}
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "globalid"
ActiveJob::Base.logger = nil
class Probe < ActiveJob::Base
  include ActiveJob::Continuable
  self.queue_adapter = :test
  def perform
    puts "attempt #{resumptions}"
    step(:start) { puts "start" }
    step(:scan, start: 0) do |s|
      puts "scan #{s.cursor} #{s.resumed?}"
      if s.cursor == 0
        s.set!(1)
        interrupt!(reason: :pause)
      end
    end
    step(:publish, isolated: true) { puts "publish" }
    step(:done) { puts "done" }
  end
end
trace = []
ActiveSupport::Notifications.subscribe(/\.active_job$/) do |event|
  p = event.payload
  case event.name
  when "step_started.active_job"
    trace << "start #{p[:step].name} #{p[:step].resumed?}"
  when "step.active_job"
    trace << "end #{p[:step].name} #{p[:interrupted]}"
  when "step_skipped.active_job"
    trace << "skip #{p[:step]}"
  when "interrupt.active_job"
    trace << "interrupt #{p[:reason]} #{p[:current_step]&.name} #{p[:completed_steps].size}"
  when "resume.active_job"
    trace << "resume #{p[:current_step]&.name} #{p[:completed_steps].size}"
  end
end
Probe.perform_now
while job = Probe.queue_adapter.enqueued_jobs.shift
  ActiveJob::Base.execute(job)
end
puts trace`)
	data, err := cmd.CombinedOutput()
	if err != nil || string(data) != out.String() {
		t.Fatalf("Rails %s\nGrail %s\n%v", data, out.String(), err)
	}
}

func TestContinuationShutdown(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "sync"
	r := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{Wait: Fixed(0, 0)}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, 1) }))
	parent, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	type position struct {
		ID    int64
		Parts []string
	}
	calls := 0
	poll, err := Select(db, nil, r.HandleTx(func(ctx context.Context, tx pgx.Tx, _ int64, _ int) error {
		return RunCursor(ctx, Step{Name: "items"}, position{}, func(c *Cursor[position]) error {
			calls++
			if !c.Resumed() {
				stop()
				if ctx.Err() != nil {
					return errors.New("worker interrupted before grace")
				}
				return c.Set(position{9007199254740993, []string{"a", "b"}})
			}
			if c.Value().ID != 9007199254740993 || strings.Join(c.Value().Parts, "") != "ab" {
				return errors.New("cursor lost")
			}
			return nil
		})
	}))
	check(t, err)
	w := Worker{Queues: []Poll{poll}, OnError: func(err error) { t.Error(err); stop() }}
	check(t, w.Run(parent))
	if calls != 1 || len(*events) < 6 || (*events)[4].Kind != ContinuationInterrupted || (*events)[4].Continuation.Reason != WorkerStopping {
		t.Fatal(calls, *events)
	}
	check(t, w.Drain(ctx))
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestContinuationRetries(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "scan"
	const next Queue[int] = "later"
	priority := int32(-9)
	policy := &ResumePolicy[int]{Wait: Fixed(0, 0), MaxResumptions: 7, Queue: next, Priority: &priority}
	r := Runner[int]{Queue: q, Resume: policy}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, 1) }))
	fail := errors.New("external error")
	handle := func(ctx context.Context, _ int64, _ int) error {
		e, _ := Current(ctx)
		if e.Resumptions > 0 && (e.Queue != "later" || e.Priority != -9) {
			t.Fatal(e)
		}
		return RunCursor(ctx, Step{Name: "items"}, 0, func(c *Cursor[int]) error {
			if c.Value() != e.Resumptions {
				t.Fatal(c.Value(), e)
			}
			if e.Resumptions == 0 {
				if err := c.Set(1); err != nil {
					return err
				}
				return fail
			}
			return c.Pause(c.Value() + 1)
		})
	}
	for i := 0; i < 8; i++ {
		worked, err := r.PerformOne(ctx, db, handle)
		if !worked || (i < 7 && err != nil) || (i == 7 && !errors.Is(err, ErrResumeLimit)) {
			t.Fatal(i, worked, err)
		}
		r.Queue = next
	}
	failures, err := next.Admin().Failures(ctx, db, 0, 10)
	check(t, err)
	if len(failures) != 1 || failures[0].Attempts != 8 {
		t.Fatal(failures)
	}
}

func TestContinuationAtomicity(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "import"
	r := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{Wait: Fixed(0, 0)}}
	_, err := db.Exec(ctx, "CREATE TABLE imported (id integer PRIMARY KEY)")
	check(t, err)
	batch, err := StartBatch(ctx, db, BatchOptions{}, func(tx pgx.Tx, id BatchID) error { return q.EnqueueWith(ctx, tx, 7, Options{Batch: id}) })
	check(t, err)
	fail := errors.New("rollback")
	handle := func(ctx context.Context, tx pgx.Tx, _ int64, _ int) error {
		return RunCursor(ctx, Step{Name: "load"}, 1, func(c *Cursor[int]) error {
			_, err := tx.Exec(ctx, "INSERT INTO imported VALUES($1)", c.Value())
			if err != nil {
				return err
			}
			e, _ := Current(ctx)
			if e.Attempt == 1 {
				if err := c.Set(2); err != nil {
					return err
				}
				return fail
			}
			if c.Value() == 1 {
				return c.Pause(2)
			}
			return nil
		})
	}
	for i := 1; i <= 3; i++ {
		worked, err := r.WorkOneTx(ctx, db, handle)
		if !worked || (i == 1 && !errors.Is(err, fail)) || (i > 1 && err != nil) {
			t.Fatal(i, worked, err)
		}
		if i == 1 {
			_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
			check(t, err)
		}
		var n int
		check(t, db.QueryRow(ctx, "SELECT count(*) FROM imported").Scan(&n))
		status, err := batch.Status(ctx, db)
		check(t, err)
		if n != i-1 || (status.FinishedAt != nil) != (i == 3) {
			t.Fatal(n, status)
		}
	}
}

func TestContinuationUpgradeAndLease(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "lease"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, 1) }))
	first, err := take(ctx, db, string(q), 0)
	check(t, err)
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	second, err := take(ctx, db, string(q), 0)
	check(t, err)
	saved := resolution{action: reschedule, progress: []byte(`{"current":"items","cursor":1}`)}
	if err = first.apply(ctx, db, saved); !errors.Is(err, ErrClaimLost) {
		t.Fatal(err)
	}
	check(t, second.apply(ctx, db, saved))
	m := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	if err = m.To(ctx, 17); err == nil {
		t.Fatal("lost continuation on downgrade")
	}
	r := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{}}
	_, err = r.PerformOne(ctx, db, func(ctx context.Context, _ int64, _ int) error {
		return RunCursor(ctx, Step{Name: "items"}, "", func(*Cursor[string]) error { t.Fatal("incompatible cursor"); return nil })
	})
	if !errors.Is(err, ErrInvalidPayload) {
		t.Fatal(err)
	}
}

func TestContinuationErrorPolicy(t *testing.T) {
	t.Parallel()
	cause := errors.New("external failure")
	for _, tc := range []struct {
		name                     string
		advance, disable, resume bool
	}{
		{"advanced", true, false, true},
		{"unchanged", false, false, false},
		{"opt out", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadContinuation([]byte(`{"current":"page","cursor":3}`))
			check(t, err)
			ctx := context.WithValue(t.Context(), continuationKey{}, c)
			err = RunCursor(ctx, Step{Name: "page"}, 0, func(cursor *Cursor[int]) error {
				if !cursor.Resumed() || cursor.Value() != 3 {
					t.Fatal(cursor.Value())
				}
				value := cursor.Value()
				if tc.advance {
					value++
				}
				if err := cursor.Set(value); err != nil {
					return err
				}
				return cause
			})
			a := attemptResult{ctx: ctx}
			p := ResumePolicy[int]{DisableResumeOnError: tc.disable}
			err = p.finish(&a, c, false, err)
			if tc.resume {
				if err != nil || a.result.wait != 5*time.Second || a.result.cause != cause || a.result.progress == nil {
					t.Fatal(err, a.result)
				}
			} else if err != cause || a.result.progress != nil {
				t.Fatal(err, a.result)
			}
		})
	}
}

func TestContinuationCursorlessCheckpoint(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	close(done)
	ctx := context.WithValue(t.Context(), stoppingKey{}, (<-chan struct{})(done))
	if err := Checkpoint(ctx); !errors.Is(err, ErrInvalidStep) {
		t.Fatal(err)
	}
	step := Step{Name: "drain"}
	c, err := loadContinuation([]byte("{}"))
	check(t, err)
	ctx = context.WithValue(ctx, continuationKey{}, c)
	err = step.Run(ctx, func() error { return Checkpoint(ctx) })
	a := attemptResult{ctx: ctx}
	p := ResumePolicy[int]{}
	check(t, p.finish(&a, c, false, err))
	resumed, err := loadContinuation(a.result.progress)
	check(t, err)
	ctx = context.WithValue(ctx, continuationKey{}, resumed)
	var ran bool
	check(t, step.Run(ctx, func() error { ran = true; return nil }))
	if !ran {
		t.Fatal("incomplete step was skipped")
	}
	// Stopping after the last step should never enqueue an empty attempt.
	a = attemptResult{ctx: ctx}
	check(t, p.finish(&a, resumed, false, nil))
	if a.result.progress != nil {
		t.Fatal(a.result)
	}
}

func TestContinuationRequiresCompatibleWorker(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	m := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	check(t, m.To(ctx, 17))
	const q Queue[int] = "deployment"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, 1) }))
	r := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{Wait: Fixed(0, 0)}}
	unexpected := func(context.Context, int64, int) error {
		t.Fatal("handler ran without continuation support")
		return nil
	}
	if _, err := r.PerformOne(ctx, db, unexpected); !errors.Is(err, ErrInvalidStep) {
		t.Fatal(err)
	}
	check(t, m.Migrate(ctx))
	replay := func() {
		failures, err := q.Admin().Failures(ctx, db, 0, 1)
		check(t, err)
		if len(failures) != 1 {
			t.Fatal(failures)
		}
		n, err := q.Admin().Retry(ctx, db, failures[0].ID)
		check(t, err)
		if n != 1 {
			t.Fatal(n)
		}
	}
	replay()
	run := func(ctx context.Context, _ int64, _ int) error {
		return RunCursor(ctx, Step{Name: "page"}, 0, func(c *Cursor[int]) error {
			if !c.Resumed() {
				return c.Pause(42)
			}
			if c.Value() != 42 {
				t.Fatal(c.Value())
			}
			return nil
		})
	}
	_, err := r.PerformOne(ctx, db, run)
	check(t, err)
	if _, err = q.PerformOne(ctx, db, unexpected); !errors.Is(err, ErrInvalidStep) {
		t.Fatal(err)
	}
	replay()
	worked, err := r.PerformOne(ctx, db, run)
	check(t, err)
	if !worked {
		t.Fatal("missing replay")
	}
	stats, err := q.Admin().Stats(ctx, db)
	check(t, err)
	if stats != (Stats{}) {
		t.Fatal(stats)
	}
}
