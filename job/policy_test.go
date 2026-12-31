package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestDelays(t *testing.T) {
	t.Parallel()
	for i, want := range []int{3, 18, 83, 258, 627} {
		if got := Polynomial(0)(i+1, nil); got != time.Duration(want)*time.Second {
			t.Error(i+1, got)
		}
	}
	for range 100 {
		if got := Polynomial(.15)(2, nil); got < 18*time.Second || got >= 20400*time.Millisecond {
			t.Fatal(got)
		}
		if got := Fixed(500*time.Millisecond, .2)(100, nil); got < 500*time.Millisecond || got >= 600*time.Millisecond {
			t.Fatal(got)
		}
	}
	for _, n := range []int{0, -1, -310, math.MinInt} {
		if got := Polynomial(0)(n, nil); got >= 0 {
			t.Errorf("invalid failure count %d gave %v", n, got)
		}
	}
	for _, n := range []int{310, 1000, math.MaxInt} {
		if got := Polynomial(.15)(n, nil); got != math.MaxInt64 {
			t.Fatal(n, got)
		}
	}
}

func TestRailsPolynomialDelays(t *testing.T) {
	t.Parallel()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	out, err := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "globalid"
require "json"
ActiveJob::Base.logger = nil
class Probe < ActiveJob::Base
  retry_on RuntimeError, attempts: :unlimited, wait: :polynomially_longer, jitter: 0
  def perform; raise "retry"; end
  def retry_job(options); @wait = options.fetch(:wait); end
  attr_reader :wait
end
job = Probe.new
print JSON.generate(Array.new(311) { job.perform_now; job.wait.to_i })
`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var seconds []int64
	check(t, json.Unmarshal(out, &seconds))
	if len(seconds) != 311 {
		t.Fatal(len(seconds))
	}
	for i, sec := range seconds {
		want := time.Duration(math.MaxInt64)
		if sec <= math.MaxInt64/int64(time.Second) {
			want = time.Duration(sec) * time.Second
		}
		if got := Polynomial(0)(i+1, nil); got != want {
			t.Fatalf("failure %d: %v, want %v", i+1, got, want)
		}
	}
}

func TestInvalidRulesDoNotClaim(t *testing.T) {
	t.Parallel()
	match := func(error) bool { return true }
	valid := Rule[int]{Name: "test", Match: match}
	for _, rules := range [][]Rule[int]{
		{{Name: "missing matcher"}}, {{Match: match}}, {valid, valid}, {{Name: "bad\x00key", Match: match}},
		{{Name: "discard", Match: match, Discard: true}}, {{Name: "invalid", Match: match, Attempts: -2}},
	} {
		r := Runner[int]{Queue: "invalid", Rules: rules}
		if worked, err := pollOne(t.Context(), nil, r.Handle(nil)); worked || err == nil {
			t.Fatal("invalid policy accepted")
		}
	}
}

func TestPolicyDecisions(t *testing.T) {
	t.Parallel()
	failed := errors.New("handler error")
	match := func(error) bool { return true }
	r := Runner[int]{Rules: []Rule[int]{{Name: "first", Match: match}, {Match: match, Discard: true}}}
	if got := r.resolve(claim{attempt: 1}, nil, failed); got.action != reschedule || got.wait < 3*time.Second || got.wait > 3150*time.Millisecond || got.rule != "first" {
		t.Fatal(got)
	}
	r.Rules[0].Match = func(error) bool { panic("broken matcher") }
	if got := r.resolve(claim{attempt: 1}, nil, failed); got.action != park || !errors.Is(got.cause, failed) || !strings.Contains(got.cause.Error(), "broken matcher") {
		t.Fatal(got)
	}
	r.Rules[0].Match = match
	r.Rules[0].Wait = Fixed(-time.Second, 0)
	if got := r.resolve(claim{attempt: 1}, nil, failed); got.action != park || !errors.Is(got.cause, failed) {
		t.Fatal(got)
	}
}

func TestNamedRetryBudgets(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	q := Queue[string]("uploads")
	timeout, offline, quota := errors.New("timeout"), errors.New("offline"), errors.New("quota")
	var delays []int
	runner := Runner[string]{Queue: q, Rules: []Rule[string]{
		{Name: "network", Attempts: 3, Match: func(err error) bool { return errors.Is(err, timeout) || errors.Is(err, offline) }, Wait: func(n int, err error) time.Duration {
			if !errors.Is(err, timeout) && !errors.Is(err, offline) {
				t.Fatal(err)
			}
			delays = append(delays, n)
			return 0
		}},
		{Name: "quota", Attempts: Unlimited, Match: func(err error) bool { return errors.Is(err, quota) }, Wait: Fixed(0, 0)},
	}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), "document") }))
	var id int64
	execute := func(cause error) {
		t.Helper()
		worked, err := pollOne(ctx, db, runner.Handle(func(_ context.Context, key int64, value string) error {
			if id == 0 {
				id = key
			}
			if key != id || value != "document" {
				t.Fatal(key, value)
			}
			return fmt.Errorf("upload: %w", cause)
		}))
		if !worked || !errors.Is(err, cause) {
			t.Fatal(worked, err)
		}
	}
	execute(timeout)
	for range 7 {
		execute(quota)
	}
	execute(offline)
	execute(timeout)
	if !slices.Equal(delays, []int{1, 2}) {
		t.Fatal(delays)
	}
	failures, err := q.Failures(ctx, pg.Wrap(db), 0, 10)
	check(t, err)
	if len(failures) != 1 || failures[0].Attempts != 10 || failures[0].JobID != id {
		t.Fatal(failures)
	}
	n, err := q.Retry(ctx, pg.Wrap(db), failures[0].ID)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	execute(offline)
	if !slices.Equal(delays, []int{1, 2, 1}) {
		t.Fatal("operator retry retained previous counts", delays)
	}
}

func TestRetryRoutingAndExhaustion(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "pending"
	const dest Queue[int] = "slow"
	p := int32(-5)
	failure := errors.New("throttled")
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "remote", Match: func(err error) bool { return errors.Is(err, failure) }, Attempts: 2, Wait: Polynomial(0), Queue: dest, Priority: &p}}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 42) }))
	handle := func(ctx context.Context, tx record.Tx, id int64, value int) error {
		if value != 42 {
			t.Fatal(value)
		}
		_, err := tx.Exec(ctx, "INSERT INTO grail_jobs.deliveries(job_id,recipient,subject,body) VALUES ($1,'','partial','')", id)
		if err != nil {
			return err
		}
		return failure
	}
	if worked, err := pollOne(ctx, db, r.HandleTx(handle)); !worked || !errors.Is(err, failure) {
		t.Fatal(worked, err)
	}
	var due bool
	var priority int32
	check(t, db.QueryRow(ctx, `UPDATE grail_jobs.pending SET available_at=available_at-interval '3 seconds'
 WHERE queue='slow' RETURNING priority, available_at BETWEEN now()-interval '2 seconds' AND now()`).Scan(&priority, &due))
	if priority != p || !due {
		t.Fatal(priority, due)
	}
	r.Queue = dest
	r.OnStop = func(ctx context.Context, tx record.Tx, _ *int, s Stop) error {
		if !errors.Is(s.Cause, failure) || s.Attempts != 2 || s.Rule != "remote" || s.Discarded {
			t.Fatal(s)
		}
		_, err := tx.Exec(ctx, "INSERT INTO grail_jobs.deliveries(job_id,recipient,subject,body) VALUES ($1,'','stopped','')", s.JobID)
		return err
	}
	if worked, err := pollOne(ctx, db, r.HandleTx(handle)); !worked || !errors.Is(err, failure) {
		t.Fatal(worked, err)
	}
	var subject string
	check(t, db.QueryRow(ctx, "SELECT subject FROM grail_jobs.deliveries").Scan(&subject))
	if subject != "stopped" {
		t.Fatal(subject)
	}
	stats, err := dest.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Failed != 1 {
		t.Fatal(stats)
	}
}

func TestStopRollbackAndFencing(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "discard"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, pg.WrapTx(tx), []int{1, 2, 3}) }))
	obsolete := errors.New("obsolete")
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Discard: true, Match: func(err error) bool { return errors.Is(err, obsolete) }}}}
	hooks := 0
	r.OnStop = func(ctx context.Context, tx record.Tx, _ *int, s Stop) error {
		hooks++
		if !s.Discarded || !errors.Is(s.Cause, obsolete) {
			t.Fatal(s)
		}
		_, err := tx.Exec(ctx, "INSERT INTO grail_jobs.deliveries(job_id,recipient,subject,body) VALUES ($1,'','notice','')", s.JobID)
		if err != nil {
			return err
		}
		if hooks == 2 {
			panic("hook failed")
		}
		return nil
	}
	handler := func(context.Context, int64, int) error { return obsolete }
	worked, err := pollOne(ctx, db, r.Handle(handler))
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
	worked, err = pollOne(ctx, db, r.Handle(handler))
	if !worked || !errors.Is(err, obsolete) || !strings.Contains(err.Error(), "hook failed") {
		t.Fatal(worked, err)
	}
	var count int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.deliveries").Scan(&count))
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if count != 1 || stats.Failed != 1 || stats.Ready != 1 {
		t.Fatal(count, stats)
	}
	stale, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE id=$1", stale.id)
	check(t, err)
	replacement, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	var attempt attemptResult
	r.decide(ctx, stale, nil, obsolete, &attempt)
	err = r.finalize(ctx, pg.Wrap(db), stale, &attempt)
	if !errors.Is(err, ErrClaimLost) || hooks != 2 {
		t.Fatal("stale callback", hooks, err)
	}
	check(t, replacement.apply(ctx, pg.Wrap(db), resolution{}))
}

func TestPolicyUpgradeAndRollback(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,attempts) VALUES ('old','1',4)`)
	check(t, err)
	upgradeCycle(t, db, nil)
	const q Queue[int] = "old"
	transient := errors.New("temporary")
	fail := func(context.Context, int64, int) error { return transient }
	worked, err := pollOne(ctx, db, q.Handle(fail))
	if !worked || !errors.Is(err, transient) {
		t.Fatal(worked, err)
	}
	failures, err := q.Failures(ctx, pg.Wrap(db), 0, 1)
	check(t, err)
	if len(failures) != 1 || failures[0].Attempts != 5 {
		t.Fatal(failures)
	}
	first := failures[0]
	retry := func(id FailureID, want int64) {
		t.Helper()
		n, retryErr := q.Retry(ctx, pg.Wrap(db), id)
		if retryErr != nil || n != want {
			t.Fatalf("retry %d affected %d, want %d: %v", id, n, want, retryErr)
		}
	}
	retry(first.ID, 1)
	runner := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "temporary", Match: func(error) bool { return true }, Attempts: 1}}}
	worked, err = pollOne(ctx, db, runner.Handle(fail))
	if !worked || !errors.Is(err, transient) {
		t.Fatal(worked, err)
	}
	refuseUninstall(t, db)
	retry(first.ID, 0)
	failures, err = q.Failures(ctx, pg.Wrap(db), first.Cursor(), 1)
	check(t, err)
	if len(failures) != 1 || failures[0].JobID != first.JobID || failures[0].ID == first.ID {
		t.Fatal(failures)
	}
	retry(failures[0].ID, 1)
	var reset bool
	check(t, db.QueryRow(ctx, "SELECT attempts=0 AND retry_counts='{}' FROM grail_jobs.pending").Scan(&reset))
	if !reset {
		t.Fatal("retry retained its budget")
	}
}

func TestExpiredLeasesWithUnlimitedRetries(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "expired"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	runner := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "all", Match: func(error) bool { return true }, Attempts: Unlimited, Wait: Fixed(0, 0)}}}
	retry := errors.New("try again")
	worked, err := pollOne(ctx, db, runner.Handle(func(context.Context, int64, int) error { return retry }))
	if !worked || !errors.Is(err, retry) {
		t.Fatal(worked, err)
	}
	for range jobrun.DefaultAttempts {
		_, takeErr := take(ctx, pg.Wrap(db), string(q), 0)
		check(t, takeErr)
		_, updateErr := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
		check(t, updateErr)
	}
	worked, err = pollOne(ctx, db, runner.Handle(func(context.Context, int64, int) error { t.Fatal("ran after final expired lease"); return nil }))
	if !worked || !errors.Is(err, jobrun.ErrClaimExpired) {
		t.Fatal(worked, err)
	}
	s, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if s.Failed != 1 {
		t.Fatal(s)
	}
}

func TestExplicitPayloadDiscard(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, "INSERT INTO grail_jobs.pending(queue,payload) VALUES('decode','{}')")
	check(t, err)
	r := Runner[int]{Queue: "decode", Rules: []Rule[int]{{Match: func(err error) bool { return errors.Is(err, ErrInvalidPayload) }, Discard: true}}}
	worked, err := pollOne(ctx, db, r.HandleTx(func(context.Context, record.Tx, int64, int) error { t.Fatal("decoded wrong type"); return nil }))
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
	s, err := r.Queue.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if s != (Stats{}) {
		t.Fatal(s)
	}
}

func TestRetryBudgetHistory(t *testing.T) {
	t.Parallel()
	want := []string{"1/slow/-2", "1", "2", "2/slow/-2", "exhausted", "stop", "discard", "stop"}
	if got := retryBudgetHistory(t); !slices.Equal(got, want) {
		t.Fatalf("retry history %q, want %q", got, want)
	}
}

func TestRailsRetryBudgets(t *testing.T) {
	t.Parallel()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	out, err := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "globalid"
require "json"
ActiveJob::Base.logger = nil
class Upload < ActiveJob::Base
  retry_on IOError, EOFError, attempts: 3, wait: ->(n) { n }, queue: "slow", priority: -2 do |job, _|
    job.trace << "exhausted"
  end
  retry_on RangeError, attempts: :unlimited, wait: ->(n) { n }
  discard_on ArgumentError do |job, _|
    job.trace << "discard"
  end
  after_discard { |job, _| job.trace << "stop" }
  def trace = @trace ||= []
  def retry_job(options)
    trace << [options[:wait], options[:queue], options[:priority]].compact.join("/")
  end
  def perform = raise(failure)
  attr_accessor :failure
end
job = Upload.new
[IOError, RangeError, RangeError, EOFError, IOError, ArgumentError].each do |cause|
  job.failure = cause
  job.perform_now
end
print JSON.generate(job.trace)
`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var want []string
	check(t, json.Unmarshal(out, &want))
	got := retryBudgetHistory(t)
	if !slices.Equal(got, want) {
		t.Fatalf("Grail %v, Rails %v", got, want)
	}
}

func retryBudgetHistory(t *testing.T) []string {
	t.Helper()
	var got []string
	network, eof, quota, bad := errors.New("network"), errors.New("eof"), errors.New("quota"), errors.New("bad")
	wait := func(n int, _ error) time.Duration { return time.Duration(n) * time.Second }
	priority := int32(-2)
	r := Runner[int]{Rules: []Rule[int]{
		{Discard: true, Match: func(e error) bool { return errors.Is(e, bad) }},
		{Name: "quota", Attempts: Unlimited, Match: func(e error) bool { return errors.Is(e, quota) }, Wait: wait},
		{Name: "network", Attempts: 3, Match: func(e error) bool { return errors.Is(e, network) || errors.Is(e, eof) }, Wait: wait, Queue: "slow", Priority: &priority, Handle: func(context.Context, record.Tx, *int, Stop) error { got = append(got, "exhausted"); return nil }},
	}}
	c := claim{counts: map[string]int{}}
	for _, cause := range []error{network, quota, quota, eof, network, bad} {
		c.attempt++
		d := r.resolve(c, nil, cause)
		switch d.action {
		case reschedule:
			c.counts[d.rule]++
			entry := fmt.Sprint(int(d.wait / time.Second))
			if d.priority != nil {
				entry += fmt.Sprintf("/%s/%d", d.queue, *d.priority)
			}
			got = append(got, entry)
		case discard:
			if d.handle != nil {
				check(t, d.handle(t.Context(), nil, Stop{}))
			} else {
				got = append(got, "discard")
			}
			got = append(got, "stop")
		case acknowledge, park, interrupted:
			t.Fatal(d)
		}
	}
	return got
}
