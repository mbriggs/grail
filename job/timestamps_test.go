package job

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// Compare submission semantics across clocks and timestamp precisions.
func checkResubmission(t *testing.T, first, retry Execution) {
	t.Helper()
	if first.EnqueuedAt.IsZero() || first.ScheduledAt != time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC) || first.Priority != 9 || first.Queue != "default" {
		t.Fatal(first)
	}
	delay := retry.ScheduledAt.Sub(retry.EnqueuedAt)
	if !retry.EnqueuedAt.After(first.EnqueuedAt) || delay < time.Hour-time.Second || delay > time.Hour+time.Second || retry.Priority != -2 || retry.Queue != "retries" {
		t.Fatal(first, retry)
	}
}

func TestRailsSubmissionTimes(t *testing.T) {
	t.Parallel()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "globalid"
require "json"
ActiveJob::Base.logger = nil
class Probe < ActiveJob::Base
  self.queue_adapter = :test
end
job = Probe.set(wait_until: Time.utc(2023), priority: 9).perform_later
job.retry_job(wait: 3600, queue: "retries", priority: -2)
print JSON.generate(Probe.queue_adapter.enqueued_jobs.map do |row|
  { EnqueuedAt: row["enqueued_at"], ScheduledAt: row["scheduled_at"],
    Queue: row["queue_name"], Priority: row["priority"] }
end)
`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var jobs []Execution
	check(t, json.Unmarshal(out, &jobs))
	if len(jobs) != 2 {
		t.Fatal(jobs)
	}
	checkResubmission(t, jobs[0], jobs[1])
}

func TestSubmissionTimes(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "default"
	const retry Queue[int] = "retries"
	at := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueBatch(ctx, pg.WrapTx(tx), []Entry[int]{{Value: 1, Options: Options{At: at, Priority: 9, Concurrency: Concurrency{Key: "task"}}}})
	}))
	priority := int32(-2)
	cause := errors.New("resubmit")
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "busy", Match: func(err error) bool { return errors.Is(err, cause) }, Wait: Fixed(time.Hour, 0), Priority: &priority, Queue: retry}}}
	var seen []Execution
	handler := func(ctx context.Context, _ int64, _ int) error {
		e, ok := Current(ctx)
		if !ok {
			t.Fatal("missing execution")
		}
		seen = append(seen, e)
		if e.Attempt == 1 {
			return cause
		}
		return nil
	}
	poll, err := Select(pg.Wrap(db), nil, r.Handle(handler), Runner[int]{Queue: retry}.Handle(handler))
	check(t, err)
	if worked, pollErr := poll(ctx); !worked || !errors.Is(pollErr, cause) {
		t.Fatal(worked, pollErr)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	worked, err := poll(ctx)
	check(t, err)
	if !worked || len(seen) != 2 || seen[0].JobID != seen[1].JobID {
		t.Fatal(seen)
	}
	checkResubmission(t, seen[0], seen[1])
	checkKinds(t, *events, EnqueueAll, Claim, Started, RetryScheduled, Claim, Started, Completed)
	for i, e := range (*events)[1:] {
		if e.Execution != seen[i/3] {
			t.Fatal(i, e)
		}
	}
}

func TestLeaseKeepsSubmissionTimes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	const q Queue[int] = "leases"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	first, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	before := first.execution(string(q))
	check(t, first.renew(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	next, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	before.Attempt++
	if before.EnqueuedAt.IsZero() || before.ScheduledAt != before.EnqueuedAt || before != next.execution(string(q)) {
		t.Fatal(before, next.execution(string(q)))
	}
}

func TestSubmissionTimesUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	const q Queue[int] = "migration"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, pg.WrapTx(tx), []int{1, 2}) }))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET enqueued_at=NULL,scheduled_at=NULL")
	check(t, err)
	handle := func(ctx context.Context, _ record.Tx, _ int64, value int) error {
		e, ok := Current(ctx)
		if !ok || e.EnqueuedAt.IsZero() != (value < 3) || e.ScheduledAt.IsZero() != (value < 3) {
			t.Fatal(value, e)
		}
		return nil
	}
	work := func() {
		worked, err := pollOne(ctx, db, q.HandleTx(handle))
		check(t, err)
		if !worked {
			t.Fatal("no work")
		}
	}
	work()
	upgradeCycle(t, db, nil)
	work()
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 3) }))
	work()
}

// A retry inside a volatile poll simulates another worker committing its
// reschedule after the outer snapshot. Both versions have attempts=1.
func TestSubmissionTimesDuringPoll(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	const q Queue[int] = "late"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	first, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	_, err = db.Exec(ctx, `CREATE FUNCTION retry_and_poll(token text)
 RETURNS TABLE(job_id bigint,attempt integer,body jsonb,counts jsonb)
 LANGUAGE plpgsql AS $$
 BEGIN
 UPDATE grail_jobs.pending SET claim_token=NULL,failed_at=NULL,priority=-42,available_at=clock_timestamp();
 RETURN QUERY SELECT * FROM grail_jobs.poll('late',token,interval '1 minute',10);
 END $$`)
	check(t, err)
	second := claim{token: "next"}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return second.poll(ctx, pg.WrapTx(tx), "retry_and_poll($1)", []any{second.token})
	}))
	if second.attempt != 2 || second.priority != -42 || !second.enqueued.Time.After(first.enqueued.Time) {
		t.Fatal(first.execution(string(q)), second.execution(string(q)))
	}
}

func TestPromotionKeepsSubmissionTimes(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "reports"
	opts := Options{At: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), Concurrency: Concurrency{Key: "account"}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, opts)
	}))
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Blocked != 1 {
		t.Fatal(stats)
	}
	var submitted time.Time
	for want := 1; want <= 2; want++ {
		worked, err := pollOne(ctx, db, q.HandleTx(func(ctx context.Context, _ record.Tx, _ int64, v int) error {
			e, ok := Current(ctx)
			if !ok || v != want || e.EnqueuedAt.IsZero() || e.ScheduledAt != opts.At {
				t.Fatal(v, e)
			}
			if want == 1 {
				submitted = e.EnqueuedAt
			} else if submitted != e.EnqueuedAt {
				t.Fatal("promotion changed enqueue time", e)
			}
			return nil
		}))
		check(t, err)
		if !worked {
			t.Fatal("missing job", want)
		}
	}
}

func expectedMicroseconds(delay time.Duration) int64 {
	us := delay.Microseconds()
	if delay%time.Microsecond != 0 {
		us++
	}
	return us
}

// Freeze the scheduling clock at the same instant as stamp_submission so
// even sub-microsecond rounding is observable without a wall-clock tolerance.
func TestRetryDelayPrecision(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	const q Queue[int] = "rounding"
	for _, progress := range [][]byte{nil, []byte("{}")} {
		for _, wait := range []time.Duration{0, 1, 999, 1000, 1001, time.Second + 999, math.MaxInt64} {
			check(t, q.Enqueue(ctx, pg.WrapTx(tx), 1))
			c, err := takeTx(ctx, pg.WrapTx(tx), string(q), 1)
			check(t, err)
			sql, args := c.transition(resolution{action: reschedule, wait: wait, progress: progress, cause: errors.New("again")})
			sql = strings.ReplaceAll(sql, "clock_timestamp()", "statement_timestamp()")
			var us int64
			check(t, tx.QueryRow(ctx, sql+" RETURNING (extract(epoch FROM scheduled_at-enqueued_at)*1000000)::bigint", args...).Scan(&us))
			want := expectedMicroseconds(wait)
			if us != want {
				t.Errorf("resume=%t wait=%v: got %d microseconds, want %d", progress != nil, wait, us, want)
			}
			_, err = tx.Exec(ctx, "DELETE FROM grail_jobs.pending WHERE id=$1", c.id)
			check(t, err)
		}
	}
}

// Compare binary parameters, COPY rows, and JSON callback specifications
// at the same instant. No scheduling path may shorten either commitment.
func TestSubmissionPrecision(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	base := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, delta := range []time.Duration{1000, 1001, 1999, 2000, time.Second - 1, (1<<53 + 1) * time.Microsecond, math.MaxInt64} {
		t.Run(delta.String(), func(t *testing.T) {
			tx, err := db.Begin(ctx)
			check(t, err)
			defer testdb.RollbackContext(ctx, t, tx)
			at := base.Add(delta).In(time.FixedZone("local", 3661))
			key := Concurrency{Key: "shared", Duration: delta}
			opts := Options{At: at, Concurrency: key}
			check(t, Queue[int]("single").EnqueueWith(ctx, pg.WrapTx(tx), 1, opts))
			check(t, Queue[int]("common").EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1}, opts))
			check(t, Queue[int]("mixed").EnqueueBatch(ctx, pg.WrapTx(tx), []Entry[int]{{Value: 1, Options: opts}}))
			_, err = StartBatch(ctx, pg.Wrap(tx), BatchOptions{OnFinish: BatchCallback{Queue: "callback", At: at, Concurrency: key}}, nil)
			check(t, err)
			_, err = StartBatch(ctx, pg.Wrap(tx), BatchOptions{OnFinish: BatchCallback{Queue: "hook", RequireProducer: true}}, nil)
			check(t, err)
			producer := Producer[BatchResult]{Queue: "hook", AroundEnqueue: func(ctx context.Context, _ record.Tx, e *Entry[BatchResult], next Next) error {
				e.Options = opts
				return next(ctx)
			}}
			worked, err := mustBatchCallbacks(t, tx, ForCallbacks(producer))(ctx)
			if err != nil || !worked {
				t.Fatal(worked, err)
			}
			task, err := Recurring("daily", "@daily", Queue[int]("daily"), 1, Options{Concurrency: key})
			check(t, err)
			check(t, task.Schedule(ctx, pg.WrapTx(tx)))
			rows, err := tx.Query(ctx, `SELECT queue, scheduled_at, (extract(epoch FROM reservation_duration)*1000000)::bigint FROM grail_jobs.pending
			 UNION ALL SELECT queue, next_at, (extract(epoch FROM reservation_duration)*1000000)::bigint FROM grail_jobs.recurring_tasks`)
			check(t, err)
			var name string
			var scheduled time.Time
			var us int64
			n, err := pgx.ForEachRow(rows, []any{&name, &scheduled, &us}, func() error {
				if name != "daily" && (scheduled.Before(at) || scheduled.Sub(at) >= time.Microsecond) {
					t.Errorf("%s: schedule drift %v", name, scheduled.Sub(at))
				}
				if want := expectedMicroseconds(delta); us != want {
					t.Errorf("%s: reservation %d microseconds, want %d", name, us, want)
				}
				return nil
			})
			check(t, err)
			if n.RowsAffected() != 6 {
				t.Fatal(n)
			}
		})
	}
}
