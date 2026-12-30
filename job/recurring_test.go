package job

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestRecurringCalendar(t *testing.T) {
	t.Parallel()
	const q Queue[int] = "mail"
	at := time.Date(2026, 3, 7, 14, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		spec  string
		delta time.Duration
	}{
		{"CRON_TZ=America/Toronto 0 9 * * *", 23 * time.Hour},
		{"0 14 * * *", 24 * time.Hour},
		{"* * * * * *", time.Second},
		{"@hourly", time.Hour},
	} {
		task, err := Recurring("test", tc.spec, q, 1, Options{})
		check(t, err)
		next, err := task.Next(at)
		check(t, err)
		if !next.Equal(at.Add(tc.delta)) {
			t.Fatal(tc, next)
		}
	}
	for _, spec := range []string{"", "bad", "TZ=UTC", "@every 0s", "@every 1.5s", "CRON_TZ=Bad/City * * * * *", "0 0 31 2 *"} {
		if _, err := Recurring("test", spec, q, 1, Options{}); err == nil {
			t.Fatal(spec)
		}
	}
	if _, err := Recurring("test", "@daily", q, 1, Options{At: at}); err == nil {
		t.Fatal("accepted explicit At")
	}
}

func TestRecurringClaims(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[string] = "reports"
	task, err := Recurring("daily", "0 9 * * *", q, "hello", Options{Priority: -3})
	check(t, err)
	s := Scheduler{CatchUp: true, Static: []Task{task}}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	at := time.Date(2025, 1, 1, 9, 0, 0, 0, time.UTC)
	reset := func() {
		_, execErr := db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=$1", at)
		check(t, execErr)
	}
	reset()
	check(t, s.Sync(ctx, pg.Wrap(db)))
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	n, err := s.Tick(ctx, pg.WrapTx(tx))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	// A competing scheduler skips the locked row without waiting.
	observed, events := captureEvents(t)
	other, cancel := context.WithTimeout(observed, 2*time.Second)
	defer cancel()
	n, err = s.Tick(other, pg.Wrap(db))
	checkKinds(t, *events, EnqueueRecurring)
	if e := (*events)[0]; !e.Skipped || e.Err != nil || e.JobID != 0 || e.TaskKey != "daily" {
		t.Fatal(e)
	}
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
	hooked := s
	hooked.Producers = []ScheduledProducer{Producer[string]{Queue: q}.Scheduled()}
	if n, err = hooked.Tick(other, pg.Wrap(db)); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	check(t, tx.Rollback(ctx))
	n, err = s.Tick(ctx, pg.Wrap(db))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	tasks, err := jobadmin.RecurringTasks(ctx, pg.Wrap(db))
	check(t, err)
	if len(tasks) != 1 || tasks[0].LastRun == nil || !tasks[0].LastRun.Equal(at) {
		t.Fatal(tasks)
	}
	var next, run time.Time
	var priority int
	check(t, db.QueryRow(ctx, `SELECT next_at,run_at,p.priority FROM grail_jobs.recurring_tasks t
 JOIN grail_jobs.recurring_executions e USING(task_key)
 JOIN grail_jobs.pending p ON p.id=e.job_id`).Scan(&next, &run, &priority))
	if !run.Equal(at) || !next.Equal(at.Add(24*time.Hour)) || priority != -3 {
		t.Fatal(next, run, priority)
	}
	removed, err := jobadmin.ClearRecurring(ctx, pg.Wrap(db), time.Now(), 1)
	check(t, err)
	if removed != 0 {
		t.Fatal("pruned live job")
	}
	worked, err := pollOne(ctx, db, q.HandleTx(func(_ context.Context, _ record.Tx, _ int64, v string) error {
		if v != "hello" {
			t.Fatal(v)
		}
		return nil
	}))
	check(t, err)
	if !worked {
		t.Fatal("no job")
	}
	reset()
	n, err = s.Tick(ctx, pg.Wrap(db))
	check(t, err)
	if n != 0 {
		t.Fatal("duplicate after completion")
	}
	removed, err = jobadmin.ClearRecurring(ctx, pg.Wrap(db), time.Now(), 1)
	check(t, err)
	if removed != 1 {
		t.Fatal(removed)
	}
}

func TestDynamicSchedule(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	task, err := Recurring("dynamic", "@daily", Queue[int]("a"), 42, Options{})
	check(t, err)
	create := func() error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return task.Schedule(ctx, pg.WrapTx(tx)) })
	}
	check(t, create())
	if create() == nil {
		t.Fatal("duplicate succeeded")
	}
	s := Scheduler{CatchUp: true, Static: []Task{task}}
	if s.Sync(ctx, pg.Wrap(db)) == nil {
		t.Fatal("static overwrote dynamic")
	}
	s.Static = []Task{}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now()")
	check(t, err)
	n, err := s.Tick(ctx, pg.Wrap(db))
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
	s.Dynamic = true
	n, err = s.Tick(ctx, pg.Wrap(db))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	refuseUninstall(t, db)
	check(t, Unschedule(ctx, pg.Wrap(db), "dynamic"))
	if !errors.Is(Unschedule(ctx, pg.Wrap(db), "dynamic"), sql.ErrNoRows) {
		t.Fatal("missing task")
	}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	upgradeCycle(t, db, nil)
	stats, err := Queue[any]("a").Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 {
		t.Fatal(stats)
	}
}

func TestRecurringFailureIsolation(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "test"
	opts := Options{Concurrency: Concurrency{Key: "busy"}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueWith(ctx, pg.WrapTx(tx), 1, opts) }))
	opts.Concurrency.OnConflict = Discard
	discard, err := Recurring("discard", "@daily", q, 2, opts)
	check(t, err)
	opts.Concurrency.Limit = 2
	broken, err := Recurring("broken", "@daily", q, 3, opts)
	check(t, err)
	normal, err := Recurring("ok", "@daily", q, 4, Options{})
	check(t, err)
	_, err = db.Exec(ctx, `CREATE FUNCTION reject_broken() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.payload='3'::jsonb THEN RAISE EXCEPTION 'broken task'; END IF; RETURN NEW; END $$;
 CREATE TRIGGER reject_broken BEFORE INSERT ON grail_jobs.pending FOR EACH ROW EXECUTE FUNCTION reject_broken()`)
	check(t, err)
	s := Scheduler{CatchUp: true, Static: []Task{discard, broken, normal}}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now()")
	check(t, err)
	if n, err := s.Tick(ctx, pg.Wrap(db)); err == nil || n != 1 {
		t.Fatal(n, err)
	}
	var due, recorded string
	check(t, db.QueryRow(ctx, "SELECT task_key FROM grail_jobs.recurring_tasks WHERE next_at<=now()").Scan(&due))
	check(t, db.QueryRow(ctx, "SELECT task_key FROM grail_jobs.recurring_executions").Scan(&recorded))
	if due != "broken" || recorded != "ok" {
		t.Fatal(due, recorded)
	}
	s.Static = []Task{normal}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	if err := Unschedule(ctx, pg.Wrap(db), "ok"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if n, err := s.Tick(ctx, pg.Wrap(db)); n != 0 || err != nil {
		t.Fatal(n, err)
	}
}

func TestRecurringRun(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	task, err := Recurring("seconds", "* * * * * *", Queue[int]("seconds"), 1, Options{})
	check(t, err)
	scheduler := Scheduler{CatchUp: true, Static: []Task{task}, Interval: 20 * time.Millisecond}
	check(t, scheduler.Sync(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now()-interval '2 seconds' WHERE task_key='seconds'")
	check(t, err)
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx, pg.Wrap(db)) }()
	for {
		select {
		case err := <-done:
			t.Fatal("scheduler exited early", err)
		case <-ctx.Done():
			t.Fatal("no recurring jobs")
		case <-time.After(10 * time.Millisecond):
			stats, err := Queue[any]("seconds").Stats(ctx, pg.Wrap(db))
			check(t, err)
			if stats.Ready >= 2 {
				cancel()
				check(t, <-done)
				return
			}
		}
	}
}

func TestRecurringShortMonth(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "reports"
	var s Scheduler
	for _, date := range []string{"29th", "31st"} {
		task, err := Recurring(date, "0 12 "+date[:2]+" * *", q, 1, Options{})
		check(t, err)
		s.Static = append(s.Static, task)
	}
	window, err := Recurring("window", "0 12 30-2 * *", q, 1, Options{})
	check(t, err)
	s.Static = append(s.Static, window)
	filtered, err := Recurring("filtered", "0 12 31 APR,MAY MON", q, 1, Options{})
	check(t, err)
	s.Static = append(s.Static, filtered)
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, `UPDATE grail_jobs.recurring_tasks SET next_at = CASE task_key
      WHEN 'window' THEN timestamptz '2024-02-02 12:00 UTC'
      WHEN 'filtered' THEN timestamptz '2023-05-31 12:00 UTC'
      WHEN '29th' THEN timestamptz '2024-01-29 12:00 UTC'
      ELSE timestamptz '2024-01-31 12:00 UTC' END`)
	check(t, err)
	n, err := (Scheduler{CatchUp: true}).Tick(ctx, pg.Wrap(db))
	check(t, err)
	if n != 4 {
		t.Fatal(n)
	}
	for key, want := range map[string]string{"window": "2024-03-01T12:00:00Z", "filtered": "2024-05-06T12:00:00Z", "29th": "2024-02-29T12:00:00Z", "31st": "2024-03-31T12:00:00Z"} {
		var next time.Time
		check(t, db.QueryRow(ctx, "SELECT next_at FROM grail_jobs.recurring_tasks WHERE task_key=$1", key).Scan(&next))
		if next.UTC().Format(time.RFC3339) != want {
			t.Errorf("%s advanced to %v, want %s", key, next, want)
		}
	}
}
