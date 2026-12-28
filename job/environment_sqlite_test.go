package job

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

var sqliteEastern = Environment{Locale: "fr", TimeZone: "Eastern Time (US & Canada)", RequestID: "desk-7"}
var tokyo = Environment{Locale: "ja", TimeZone: "Asia/Tokyo", RequestID: "desk-8"}

func scoped(t *testing.T, env Environment) context.Context {
	t.Helper()
	ctx, err := WithEnvironment(t.Context(), env)
	mustOK(t, err)
	return ctx
}

func checkEnvironment(t *testing.T, ctx context.Context, want Environment) {
	t.Helper()
	if got := CurrentEnvironment(ctx); got != want {
		t.Fatalf("environment %+v, want %+v", got, want)
	}
	zone := Location(ctx)
	switch want.TimeZone {
	case "Eastern Time (US & Canada)":
		if time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC).In(zone).Hour() != 19 {
			t.Fatal(zone)
		}
	case "":
		if zone != time.UTC {
			t.Fatal(zone)
		}
	default:
		if zone.String() != want.TimeZone {
			t.Fatal(zone)
		}
	}
}

func TestSQLiteEnvironmentAttempts(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "reports"
	const child Queue[int] = "children"
	mustOK(t, q.Submit(scoped(t, sqliteEastern), records, 1))
	mustOK(t, q.Submit(scoped(t, tokyo), records, 2))
	mustOK(t, q.Submit(t.Context(), records, 3))
	parent := Environment{Locale: "it", TimeZone: "Europe/Rome", RequestID: "worker"}
	worker := report.WithFields(scoped(t, parent), report.Fields{"request_id": "worker"})
	var ids []string
	worker = report.WithSubscriber(worker, "log", func(ctx context.Context, e report.Event) { ids = append(ids, e.Fields["request_id"]) })
	want := []Environment{sqliteEastern, tokyo, {}}
	handle := func(ctx context.Context, tx record.Tx, _ int64, v int) error {
		checkEnvironment(t, ctx, want[v-1])
		return child.Enqueue(ctx, tx, v)
	}
	cause := errors.New("retry")
	stops := 0
	r := Runner[int]{Queue: child, Attempts: 2, Wait: time.Hour, OnStop: func(ctx context.Context, _ record.Tx, _ *int, _ Stop) error {
		stops++
		checkEnvironment(t, ctx, want[stops-1])
		return nil
	}}
	fail := func(ctx context.Context, _ int64, v int) error {
		checkEnvironment(t, ctx, want[v-1])
		return cause
	}
	poll, err := Select(sqlite.Wrap(other), nil, Runner[int]{Queue: q}.HandleTx(handle), r.Handle(fail))
	mustOK(t, err)
	for range want {
		if ok, err := poll(worker); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	for range 2 {
		for range want {
			if ok, err := poll(worker); !ok || !errors.Is(err, cause) {
				t.Fatal(ok, err)
			}
		}
		expire(t, db)
	}
	checkEnvironment(t, worker, parent)
	if stops != 3 || len(ids) != 3 || ids[0] != sqliteEastern.RequestID || ids[1] != tokyo.RequestID || ids[2] != "" {
		t.Fatal(stops, ids)
	}
}

func TestSQLiteEnvironmentBatchAndSchedule(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "reports"
	const done Queue[BatchResult] = "done"
	batch := BatchOptions{OnFinish: BatchCallback{Queue: done}}
	_, err := StartBatch(scoped(t, sqliteEastern), records, batch, func(tx record.Tx, id BatchID) error {
		return q.EnqueueWith(t.Context(), tx, 1, Options{Batch: id})
	})
	mustOK(t, err)
	s := Scheduler{TimeZone: "Europe/Rome", Static: []Task{scheduleTask(t, "daily", "@daily", 2, Options{})}}
	mustOK(t, s.Sync(scoped(t, sqliteEastern), records))
	setDue(t, db, time.UnixMilli(0))
	if n, tickErr := s.Tick(scoped(t, tokyo), records); tickErr != nil || n != 1 {
		t.Fatal(n, tickErr)
	}
	worker := scoped(t, tokyo)
	for i, want := range []Environment{{}, tokyo} {
		worked, pollErr := q.Handle(func(ctx context.Context, _ int64, v int) error {
			if v != i+1 {
				t.Fatal(v)
			}
			checkEnvironment(t, ctx, want)
			return nil
		}).mustPoll(t, other)(worker)
		if !worked || pollErr != nil {
			t.Fatal(worked, pollErr)
		}
	}
	if n, sweepBatchesErr := (Dispatcher{BatchSize: 1}).SweepBatches(worker, sqlite.Wrap(other)); sweepBatchesErr != nil || n != 1 {
		t.Fatal(n, sweepBatchesErr)
	}
	worked, err := done.Handle(func(ctx context.Context, _ int64, _ BatchResult) error {
		checkEnvironment(t, ctx, sqliteEastern)
		return nil
	}).mustPoll(t, other)(worker)
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestInvalidEnvironment(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	const q Queue[int] = "reports"
	ctx := scoped(t, sqliteEastern)
	mustOK(t, q.Submit(ctx, sqlite.Wrap(db), 1))
	_, err := db.ExecContext(ctx, `UPDATE grail_jobs_pending SET environment=CAST('{"timezone":"missing/zone","request_id":"wrong"}' AS BLOB)`)
	mustOK(t, err)
	stopped := false
	r := Runner[int]{Queue: q, OnStop: func(ctx context.Context, _ record.Tx, value *int, s Stop) error {
		checkEnvironment(t, ctx, Environment{})
		stopped = value != nil && *value == 1
		return nil
	}}
	worked, err := r.HandleTx(func(context.Context, record.Tx, int64, int) error {
		t.Fatal("ran with invalid settings")
		return nil
	}).mustPoll(t, db)(ctx)
	if !worked || !stopped || !errors.Is(err, ErrInvalidPayload) || !errors.Is(err, ErrDeserialization) {
		t.Fatal(worked, stopped, err)
	}
	failures, err := q.Failures(ctx, sqlite.Wrap(db), 0, 1)
	if err != nil || len(failures) != 1 || failures[0].Attempts != 1 {
		t.Fatal(failures, err)
	}
}

func TestSQLiteEnvironmentUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "jobs.db")
	m := migrate.Runner{SQLitePath: path, Sources: []fs.FS{SQLiteMigrations()}}
	mustOK(t, m.To(ctx, 10))
	db, err := sql.Open("sqlite", path+"?_txlock=immediate")
	mustOK(t, err)
	defer testcases.Close(t, db)
	_, err = db.ExecContext(ctx, "INSERT INTO grail_jobs_pending(queue,payload) VALUES('reports',CAST('1' AS BLOB))")
	mustOK(t, err)
	mustOK(t, m.Migrate(ctx))
	const q Queue[int] = "reports"
	const done Queue[BatchResult] = "done"
	drain := func() {
		t.Helper()
		ok, pollErr := q.Handle(func(ctx context.Context, _ int64, _ int) error {
			checkEnvironment(t, ctx, Environment{})
			return nil
		}).mustPoll(t, db)(scoped(t, tokyo))
		if !ok || pollErr != nil {
			t.Fatal(ok, pollErr)
		}
	}
	drain()
	_, err = StartBatch(scoped(t, sqliteEastern), sqlite.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: done}}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueWith(ctx, tx, 1, Options{Batch: id})
	})
	mustOK(t, err)
	drain()
	protected := func() {
		t.Helper()
		if err := m.To(ctx, 10); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
			t.Fatal("downgrade lost environment", err)
		}
		mustOK(t, m.Migrate(ctx)) // The refusal kept the jobs, but newer migrations are already undone.
	}
	protected()
	if n, err := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, sqlite.Wrap(db)); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	protected()
	if ok, err := done.Handle(func(ctx context.Context, _ int64, _ BatchResult) error {
		checkEnvironment(t, ctx, sqliteEastern)
		return nil
	}).mustPoll(t, db)(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	mustOK(t, m.To(ctx, 10))
	mustOK(t, m.Migrate(ctx))
}

func TestEnvironmentTrace(t *testing.T) {
	t.Parallel()
	const want = "parent|fr|Eastern Time (US & Canada)\nparent|ja|Asia/Tokyo\nchild|fr|Eastern Time (US & Canada)\nstop|fr|Eastern Time (US & Canada)\nchild|ja|Asia/Tokyo\nstop|ja|Asia/Tokyo\n"
	if got := environmentTrace(t); got != want {
		t.Fatalf("event history %q, want %q", got, want)
	}
}

func TestRailsSQLiteEnvironment(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "globalid"
ActiveJob::Base.logger = nil
I18n.available_locales = [:en, :fr, :ja]
class Probe < ActiveJob::Base
  self.queue_adapter = :test
  def record(stage)
    puts [stage, I18n.locale, Time.zone.name].join("|")
  end
  rescue_from(RuntimeError) { record("stop") }
  def perform(stage)
    record(stage)
    raise "offline" if stage == "child"
    Probe.perform_later("child")
  end
end
[[:fr,"Eastern Time (US & Canada)"],[:ja,"Asia/Tokyo"]].each do |locale, zone|
  Time.use_zone(zone) { I18n.with_locale(locale) { Probe.perform_later("parent") } }
end
Time.use_zone("UTC") do
  while row = Probe.queue_adapter.enqueued_jobs.shift
    ActiveJob::Base.execute(row)
    raise "leaked" unless Time.zone.name == "UTC" && I18n.locale == :en
  end
end`)
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(data))
	}
	if got := environmentTrace(t); got != string(data) {
		t.Fatalf("Rails %s\nSQLite %s", data, got)
	}
}

func environmentTrace(t *testing.T) string {
	t.Helper()
	db, _ := openQueue(t)
	const q Queue[string] = "probe"
	for _, env := range []Environment{sqliteEastern, tokyo} {
		mustOK(t, q.Submit(scoped(t, env), sqlite.Wrap(db), "parent"))
	}
	var trace strings.Builder
	capture := func(ctx context.Context, stage string) {
		env := CurrentEnvironment(ctx)
		fmt.Fprintln(&trace, stage+"|"+env.Locale+"|"+env.TimeZone)
	}
	r := Runner[string]{Queue: q, Attempts: 1, OnStop: func(ctx context.Context, _ record.Tx, _ *string, _ Stop) error {
		capture(ctx, "stop")
		return nil
	}}
	offline := errors.New("offline")
	poll := r.Handle(func(ctx context.Context, _ int64, stage string) error {
		capture(ctx, stage)
		if stage == "child" {
			return offline
		}
		return q.Submit(ctx, sqlite.Wrap(db), "child")
	}).mustPoll(t, db)
	for i := range 4 {
		ok, err := poll(t.Context())
		if !ok || i < 2 && err != nil || i >= 2 && !errors.Is(err, offline) {
			t.Fatal(i, ok, err)
		}
	}
	return trace.String()
}
