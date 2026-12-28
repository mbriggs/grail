package job

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

func runRuleHandlers(t *testing.T) string {
	t.Helper()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "probe"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, pg.WrapTx(tx), []int{1, 2}) }))
	var trace strings.Builder
	ctx = report.WithSubscriber(ctx, "trace", func(ctx context.Context, e report.Event) {
		execution, ok := Current(ctx)
		if !ok || e.Fields["queue"] != "probe" || e.Fields["attempt"] != "1" || execution.Attempt != 1 {
			t.Fatal(execution, e.Fields)
		}
		fmt.Fprintln(&trace, "report", e.Handled, e.Severity, e.Source)
	})
	transient := errors.New("transient")
	invalid := errors.New("invalid")
	r := Runner[int]{Queue: q, Rules: []Rule[int]{
		{Name: "remote", Report: true, Attempts: 2, Wait: Fixed(0, 0), Match: func(err error) bool { return errors.Is(err, transient) },
			Handle: func(ctx context.Context, tx record.Tx, value *int, s Stop) error {
				if !s.Discarded || s.Attempts != 2 || s.Rule != "remote" || !errtree.Exact(s.Cause, transient) {
					t.Fatal(s)
				}
				fmt.Fprintln(&trace, "handled", *value)
				return nil
			}},
		{Discard: true, Report: true, Match: func(err error) bool { return errors.Is(err, invalid) }, Handle: func(ctx context.Context, tx record.Tx, value *int, s Stop) error {
			if !s.Discarded || s.Attempts != 1 || s.Rule != "" || !errtree.Exact(s.Cause, invalid) {
				t.Fatal(s)
			}
			fmt.Fprintln(&trace, "discard", *value)
			return nil
		}},
	}, OnStop: func(ctx context.Context, tx record.Tx, _ *int, s Stop) error {
		e, ok := Current(ctx)
		if !ok || e.JobID != s.JobID || e.Attempt != s.Attempts {
			t.Fatal(e, s)
		}
		var v int
		if err := record.ScanRow(ctx, tx, "SELECT payload::int FROM grail_jobs.pending WHERE id=$1", []any{s.JobID}, &v); err != nil {
			return err
		}
		fmt.Fprintln(&trace, "after", v)
		return nil
	}}
	handle := func(ctx context.Context, _ int64, v int) error {
		if v == 1 {
			return transient
		}
		return invalid
	}
	_, err := pollOne(ctx, db, r.Handle(handle))
	if !errors.Is(err, transient) || trace.String() != "report true warning application.active_job\n" {
		t.Fatal(err, trace.String())
	}
	for range 2 {
		worked, performOneErr := pollOne(ctx, db, r.Handle(handle))
		check(t, performOneErr)
		if !worked {
			t.Fatal("missing job")
		}
	}
	checkKinds(t, *events, EnqueueAll, Claim, Started, RetryScheduled, Claim, Started, Discarded, Claim, Started, Discarded)
	if trace.String() != "report true warning application.active_job\nhandled 1\nafter 1\nreport true warning application.active_job\ndiscard 2\nafter 2\n" {
		t.Fatal(trace.String())
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats != (Stats{}) {
		t.Fatal(stats)
	}
	return trace.String()
}

func TestRuleHandlers(t *testing.T) {
	t.Parallel()
	runRuleHandlers(t)
}

func TestRailsRuleHandlers(t *testing.T) {
	t.Parallel()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	trace := runRuleHandlers(t)
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "globalid"
require "active_support/error_reporter"
ActiveJob::Base.logger = nil
class Capture
  def report(error, handled:, severity:, source:, **)
    puts ["report", handled, severity, source].join(" ")
  end
end
ActiveSupport.error_reporter = ActiveSupport::ErrorReporter.new(Capture.new)
class Probe < ActiveJob::Base
  self.queue_adapter = :test
  retry_on RuntimeError, attempts: 2, wait: 0, report: true do |job, error|
    puts "handled #{job.arguments.first}"
  end
  discard_on ArgumentError, report: true do |job, error|
    puts "discard #{job.arguments.first}"
  end
  after_discard { |job, error| puts "after #{job.arguments.first}" }
  def perform(n)
    raise(n == 1 ? RuntimeError : ArgumentError)
  end
end
Probe.perform_now(1)
ActiveJob::Base.execute(Probe.queue_adapter.enqueued_jobs.shift)
Probe.perform_now(2)
`)
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != trace {
		t.Fatal(string(out), err, trace)
	}
}

func TestRuleHandlerAtomicity(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "audit"
	_, err := db.Exec(ctx, `CREATE TABLE audit (value integer);
 INSERT INTO grail_jobs.pending(queue,payload) VALUES ('audit','1'),('audit','2'),('audit','3'),('audit','"bad"')`)
	check(t, err)
	cause := errors.New("job failure")
	rejected := errors.New("audit rejected")
	var calls, stops int
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{
		Discard: true, Match: func(error) bool { return true },
		Handle: func(ctx context.Context, tx record.Tx, v *int, s Stop) error {
			calls++
			if v == nil {
				if !errors.Is(s.Cause, ErrInvalidPayload) {
					t.Fatal(s)
				}
				return nil
			}
			if _, execErr := tx.Exec(ctx, "INSERT INTO audit VALUES($1)", *v); execErr != nil {
				return execErr
			}
			switch *v {
			case 1:
				return rejected
			case 2:
				panic("bad callback")
			}
			return nil
		},
	}}, OnStop: func(ctx context.Context, tx record.Tx, _ *int, s Stop) error {
		stops++
		if errtree.Exact(s.Cause, cause) {
			return rejected
		}
		return nil
	}}
	for i := 1; i <= 4; i++ {
		worked, workOneTxErr := pollOne(ctx, db, r.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, v int) error {
			if _, execErr := tx.Exec(ctx, "INSERT INTO audit VALUES(-1)"); execErr != nil {
				return execErr
			}
			return cause
		}))
		if !worked || i <= 3 && !errors.Is(workOneTxErr, cause) || i == 4 && workOneTxErr != nil {
			t.Fatal(i, worked, workOneTxErr)
		}
		if (i == 1 || i == 3) && !errors.Is(workOneTxErr, rejected) {
			t.Fatal(workOneTxErr)
		}
		if i == 2 && !strings.Contains(workOneTxErr.Error(), "bad callback") {
			t.Fatal(workOneTxErr)
		}
	}
	var n int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM audit").Scan(&n))
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Failed != 3 || n != 0 || calls != 4 || stops != 2 {
		t.Fatal(stats, n, calls, stops)
	}
}

func TestRuleHandlerFencing(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[string] = "export"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), "account") }))
	stale, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	var called int
	failure := errors.New("permanent")
	r := Runner[string]{Queue: q, Rules: []Rule[string]{{
		Match:    func(err error) bool { return errtree.Exact(err, failure) },
		Name:     "export",
		Attempts: 1,
		Handle: func(ctx context.Context, tx record.Tx, value *string, s Stop) error {
			called++
			_, execErr := tx.Exec(ctx, `INSERT INTO grail_jobs.deliveries(job_id,recipient,subject,body) VALUES($1,$2,'fallback','')`, s.JobID, *value)
			return execErr
		},
	}}}
	worked, err := pollOne(ctx, db, r.Handle(func(ctx context.Context, _ int64, v string) error {
		value := "stale"
		var attempt attemptResult
		r.decide(ctx, stale, &value, failure, &attempt)
		finalizeErr := r.finalize(ctx, pg.Wrap(db), stale, &attempt)
		if !errors.Is(finalizeErr, ErrClaimLost) || called != 0 {
			t.Fatal(finalizeErr, called)
		}
		return failure
	}))
	check(t, err)
	if !worked || called != 1 {
		t.Fatal(worked, called)
	}
	var recipient string
	check(t, db.QueryRow(ctx, "SELECT recipient FROM grail_jobs.deliveries WHERE job_id=$1", stale.id).Scan(&recipient))
	if recipient != "account" {
		t.Fatal(recipient)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats != (Stats{}) {
		t.Fatal(stats)
	}
}
