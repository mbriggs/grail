package job

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/web"
)

var eastern = Environment{Locale: "fr", TimeZone: "Eastern Time (US & Canada)"}

func TestEnvironment(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, bad := range []Environment{{RequestID: "x\n"}, {RequestID: strings.Repeat("a", 129)}, {Locale: "fr\x00"}, {Locale: "\xff"}, {TimeZone: "Local"}, {TimeZone: "bogus"}} {
		if _, err := WithEnvironment(ctx, bad); err == nil {
			t.Fatal(bad)
		}
	}
	scoped, err := WithEnvironment(ctx, eastern)
	check(t, err)
	if CurrentEnvironment(ctx) != (Environment{}) || Location(ctx) != time.UTC || CurrentEnvironment(scoped) != eastern {
		t.Fatal("scope leaked")
	}
	for month, want := range map[time.Month]int{1: -5, 7: -4} {
		_, offset := time.Date(2026, month, 1, 0, 0, 0, 0, time.UTC).In(Location(scoped)).Zone()
		if offset != want*3600 {
			t.Fatal(month, offset)
		}
	}
}

func TestRequestEnvironment(t *testing.T) {
	t.Parallel()
	outer := eastern
	outer.RequestID = "outer"
	parent, err := WithEnvironment(t.Context(), outer)
	check(t, err)
	r := httptest.NewRequestWithContext(parent, "GET", "/", nil)
	r.Header.Set("X-Request-ID", "caller")
	web.RequestIDs(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		want := eastern
		want.RequestID = w.Header().Get("X-Request-ID")
		if want.RequestID == "" || want.RequestID == "outer" || want.RequestID == "caller" || CurrentEnvironment(ctx) != want {
			t.Fatalf("request settings %+v, want %+v", CurrentEnvironment(ctx), want)
		}
		explicit, err := WithEnvironment(ctx, outer)
		check(t, err)
		if CurrentEnvironment(explicit) != outer || web.RequestID(explicit) != want.RequestID {
			t.Fatal("job override changed the HTTP ID or lost the explicit ID")
		}
		plain, err := restoreEnvironment(ctx, []byte("{}"))
		check(t, err)
		if CurrentEnvironment(plain) != (Environment{}) || CurrentEnvironment(ctx) != want {
			t.Fatal("worker and plain job shared settings")
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
	if CurrentEnvironment(parent) != outer {
		t.Fatal("request changed parent")
	}
}

func TestRailsEnvironment(t *testing.T) {
	t.Parallel()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "globalid"
require "json"
ActiveJob::Base.logger=nil
I18n.available_locales=[:en,:fr]
class Probe < ActiveJob::Base
 def perform
   print JSON.generate(locale: I18n.locale, timezone: Time.zone.name)
 end
end
job=Time.use_zone("Eastern Time (US & Canada)") { Probe.new }
wire=I18n.with_locale(:fr) { JSON.generate(job.serialize) }
Time.use_zone("UTC") do
 ActiveJob::Base.execute(JSON.parse(wire))
 raise unless Time.zone.name=="UTC" && I18n.locale==:en
end`)
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(data))
	}
	ctx, err := restoreEnvironment(t.Context(), data)
	check(t, err)
	if CurrentEnvironment(ctx) != eastern {
		t.Fatal(string(data))
	}
}

func TestEnvironmentAttempts(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	worker, err := WithEnvironment(ctx, Environment{Locale: "it", TimeZone: "Europe/Rome"})
	check(t, err)
	submit, err := WithEnvironment(ctx, eastern)
	check(t, err)
	const q Queue[int] = "jobs"
	const child Queue[int] = "child"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(submit, pg.WrapTx(tx), 42) }))
	temporary := errors.New("retry")
	verify := func(ctx context.Context) {
		t.Helper()
		if CurrentEnvironment(ctx) != eastern {
			t.Fatal(CurrentEnvironment(ctx))
		}
	}
	calls := 0
	r := Runner[int]{
		Queue: q,
		Resolve: func(ctx context.Context, _ record.Tx, _ *int) error {
			verify(ctx)
			calls++
			return nil
		},
		AroundPerform: func(ctx context.Context, _ record.Tx, _ *int, next Next) error {
			verify(ctx)
			return next(ctx)
		},
	}
	_, err = pollOne(worker, db, r.Handle(func(ctx context.Context, _ int64, v int) error { verify(ctx); return temporary }))
	if !errors.Is(err, temporary) {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	poll, err := Select(pg.Wrap(db), nil, r.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, v int) error {
		verify(ctx)
		if v != 42 || calls != 2 {
			t.Fatal(v, calls)
		}
		return child.EnqueueBatch(ctx, tx, []Entry[int]{{Value: v}})
	}))
	check(t, err)
	worked, err := poll(worker)
	check(t, err)
	if !worked {
		t.Fatal("retry missed")
	}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return child.Enqueue(ctx, pg.WrapTx(tx), 7) }))
	for _, want := range []Environment{eastern, {}} {
		worked, err = pollOne(worker, db, child.Handle(func(ctx context.Context, _ int64, v int) error {
			if CurrentEnvironment(ctx) != want {
				t.Fatal(v, CurrentEnvironment(ctx))
			}
			return nil
		}))
		check(t, err)
		if !worked {
			t.Fatal("missing child")
		}
	}
	if CurrentEnvironment(worker).Locale != "it" {
		t.Fatal("worker context changed")
	}
}

func TestEnvironmentBatchAndSchedule(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	scoped, err := WithEnvironment(ctx, eastern)
	check(t, err)
	const cb Queue[BatchResult] = "finish"
	for _, hook := range []bool{false, true} {
		_, err = StartBatch(scoped, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: cb, RequireProducer: hook}}, nil)
		check(t, err)
		if hook {
			p := Producer[BatchResult]{Queue: cb, AroundEnqueue: func(ctx context.Context, _ record.Tx, _ *Entry[BatchResult], next Next) error {
				if CurrentEnvironment(ctx) != eastern {
					t.Fatal("callback producer")
				}
				return next(ctx)
			}}
			_, err = mustBatchCallbacks(t, db, ForCallbacks(p))(ctx)
			check(t, err)
		}
		worked, performOneErr := pollOne(ctx, db, cb.Handle(func(ctx context.Context, _ int64, _ BatchResult) error {
			if CurrentEnvironment(ctx) != eastern {
				t.Fatal("callback environment")
			}
			return nil
		}))
		check(t, performOneErr)
		if !worked {
			t.Fatal("missing callback")
		}
	}
	const q Queue[int] = "daily"
	task, err := Recurring("daily", "@daily", q, 1, Options{})
	check(t, err)
	s := Scheduler{Static: []Task{task}}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now()")
	check(t, err)
	n, err := s.Tick(scoped, pg.Wrap(db))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	worked, err := pollOne(ctx, db, q.Handle(func(ctx context.Context, _ int64, _ int) error {
		if CurrentEnvironment(ctx) != eastern {
			t.Fatal("recurring environment")
		}
		return nil
	}))
	check(t, err)
	if !worked {
		t.Fatal("missing occurrence")
	}
}

func TestEnvironmentUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "jobs"
	scoped, err := WithEnvironment(ctx, eastern)
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(scoped, pg.WrapTx(tx), 1) }))
	refuseUninstall(t, db)
	upgradeCycle(t, db, nil)
	_, err = db.Exec(ctx, `UPDATE grail_jobs.pending SET environment='{"timezone":"bogus"}'`)
	check(t, err)
	_, err = pollOne(scoped, db, q.Handle(func(context.Context, int64, int) error { t.Fatal("invalid environment"); return nil }))
	if !errors.Is(err, ErrInvalidPayload) {
		t.Fatal(err)
	}
	var failed bool
	check(t, db.QueryRow(ctx, "SELECT failed_at IS NOT NULL FROM grail_jobs.pending").Scan(&failed))
	if !failed {
		t.Fatal("invalid job was retried")
	}
}

// A hook can override its own delivery without changing the sibling callback.
// The sweeper's environment belongs to neither.
func TestEnvironmentCallbackPair(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	scoped, err := WithEnvironment(ctx, eastern)
	check(t, err)
	const finish Queue[BatchResult] = "finish"
	const success Queue[BatchResult] = "success"
	_, err = StartBatch(scoped, pg.Wrap(db), BatchOptions{OnSuccess: BatchCallback{Queue: success, RequireProducer: true}, OnFinish: BatchCallback{Queue: finish}}, nil)
	check(t, err)
	override := Environment{Locale: "ja", TimeZone: "Asia/Tokyo"}
	p := Producer[BatchResult]{Queue: success, AroundEnqueue: func(ctx context.Context, _ record.Tx, _ *Entry[BatchResult], next Next) error {
		inner, withEnvironmentErr := WithEnvironment(ctx, override)
		if withEnvironmentErr != nil {
			return withEnvironmentErr
		}
		return next(inner)
	}}
	_, err = mustBatchCallbacks(t, db, ForCallbacks(p))(ctx)
	check(t, err)
	for q, want := range map[Queue[BatchResult]]Environment{success: override, finish: eastern} {
		worked, err := pollOne(ctx, db, q.Handle(func(ctx context.Context, _ int64, _ BatchResult) error {
			if got := CurrentEnvironment(ctx); got != want {
				t.Errorf("%s got %+v want %+v", q, got, want)
			}
			return nil
		}))
		check(t, err)
		if !worked {
			t.Fatal("missing callback", q)
		}
	}
}

// Materialize the job inside the volatile poll to deterministically reproduce
// a job becoming visible after the outer statement acquired its snapshot.
func TestEnvironmentLateClaim(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(ctx, `
 CREATE FUNCTION late_claim(token text, env jsonb)
 RETURNS TABLE(job_id bigint, attempt integer, body jsonb, counts jsonb)
 LANGUAGE plpgsql AS $$
 BEGIN
   INSERT INTO grail_jobs.pending(queue,payload,environment) VALUES('late','7',env);
   RETURN QUERY SELECT * FROM grail_jobs.poll('late',token,interval '1 minute',10);
 END $$`)
	check(t, err)
	c := claim{token: "owned"}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return c.poll(ctx, pg.WrapTx(tx), "late_claim($1,$2)", []any{c.token, eastern}) }))
	scoped, err := restoreEnvironment(ctx, c.environment)
	check(t, err)
	if CurrentEnvironment(scoped) != eastern {
		t.Fatal("missed environment")
	}
	lost := claim{token: "stale"}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return lost.poll(ctx, pg.WrapTx(tx), "late_claim($1,$2)", []any{"replacement", eastern})
	}); !errors.Is(err, ErrClaimLost) {
		t.Fatal(err)
	}
}

// Rails translation_test.rb and timezones_test.rb both cover rescue handlers.
func TestEnvironmentOnStop(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	scoped, err := WithEnvironment(ctx, eastern)
	check(t, err)
	const q Queue[int] = "terminal"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueWith(scoped, pg.WrapTx(tx), 1, Options{Concurrency: Concurrency{Key: "east"}})
	}))
	stopped := false
	r := Runner[int]{
		Queue: q,
		Rules: []Rule[int]{{Discard: true, Match: func(error) bool { return true }}},
		OnStop: func(ctx context.Context, _ record.Tx, _ *int, _ Stop) error {
			stopped = true
			if CurrentEnvironment(ctx) != eastern || Location(ctx).String() != "America/New_York" {
				t.Error("terminal callback lost environment")
			}
			return nil
		},
	}
	failure := errors.New("terminal")
	worked, err := pollOne(ctx, db, r.Handle(func(context.Context, int64, int) error { return failure }))
	if !worked || !stopped || err != nil {
		t.Fatal(worked, stopped, err)
	}
}

// A scheduler's calendar, an execution environment and a reporting window
// can all use different zones. The two endpoints have the same local clock.
func TestRecurringRetryZones(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	env := Environment{TimeZone: "UTC", Locale: "en"}
	schedule, err := WithEnvironment(ctx, env)
	check(t, err)
	worker, err := WithEnvironment(ctx, Environment{TimeZone: "Europe/Rome"})
	check(t, err)
	toronto, err := time.LoadLocation("America/Toronto")
	check(t, err)
	start := time.Date(2025, 11, 2, 5, 30, 0, 123456789, time.UTC)
	a := calendar.ZonedTime{Time: start.In(toronto)}
	b := calendar.ZonedTime{Time: a.Add(time.Hour)}
	type window = testcases.Range[calendar.ZonedTime]
	const q Queue[window] = "reports"
	task, err := Recurring("hour", "@daily", q, window{Begin: &a, End: &b, ExcludeEnd: true}, Options{})
	check(t, err)
	a.Time = time.Time{} // Registration owns a snapshot.
	hooks := 0
	p := Producer[window]{Queue: q, AroundEnqueue: func(ctx context.Context, _ record.Tx, e *Entry[window], next Next) error {
		hooks++
		e.Options.Priority = 2
		return next(ctx)
	}}
	s := Scheduler{TimeZone: "Asia/Tokyo", Static: []Task{task}, Producers: []ScheduledProducer{p.Scheduled()}}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=statement_timestamp()")
	check(t, err)
	n, err := s.Tick(schedule, pg.Wrap(db))
	check(t, err)
	if n != 1 || hooks != 1 {
		t.Fatal(n, hooks)
	}
	var next time.Time
	check(t, db.QueryRow(ctx, "SELECT next_at FROM grail_jobs.recurring_tasks").Scan(&next))
	if next.UTC().Hour() != 15 || next.UTC().Minute() != 0 {
		t.Fatal("expected midnight in Tokyo", next)
	}
	transient := errors.New("retry")
	r := Runner[window]{Queue: q, Rules: []Rule[window]{{
		Name: "retry", Match: func(err error) bool { return errors.Is(err, transient) },
		Wait: Fixed(0, 0), Attempts: 2,
	}}}
	calls := 0
	var jobID int64
	handle := func(ctx context.Context, id int64, w window) error {
		calls++
		if CurrentEnvironment(ctx) != env || Location(ctx) != time.UTC {
			t.Errorf("attempt %d got environment %v, location %v", calls, CurrentEnvironment(ctx), Location(ctx))
		}
		if w.Begin == nil || w.End == nil || !w.ExcludeEnd || !w.Begin.Equal(start) || !w.End.Equal(start.Add(time.Hour)) ||
			w.Begin.Location().String() != toronto.String() || w.End.Location().String() != toronto.String() {
			t.Fatalf("attempt %d changed window %+v", calls, w)
		}
		if calls == 1 {
			jobID = id
			w.Begin.Time = time.Time{}
			return transient
		}
		if id != jobID {
			t.Fatal(id, jobID)
		}
		return nil
	}
	if ok, performOneErr := pollOne(worker, db, r.Handle(handle)); !ok || !errors.Is(performOneErr, transient) {
		t.Fatal(ok, performOneErr)
	}
	ok, err := pollOne(worker, db, r.HandleTx(func(ctx context.Context, _ record.Tx, id int64, w window) error { return handle(ctx, id, w) }))
	if !ok || err != nil || calls != 2 || hooks != 1 {
		t.Fatal(ok, err, calls, hooks)
	}
}
