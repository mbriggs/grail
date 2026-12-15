package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/report"
)

// Replacing the original cron expressions with phrases must preserve
// overdue cleanup work when the scheduler restarts.
func TestMaintenanceUpgrade(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	scheduler, err := maintenance()
	check(t, err)
	check(t, scheduler.Sync(ctx, db))
	_, err = db.Exec(ctx, `UPDATE grail_jobs.recurring_tasks SET next_at='2024-01-01 00:00Z',
 schedule=CASE task_key WHEN 'trim_cable' THEN '*/5 * * * *' WHEN 'expire_verifications' THEN '12 * * * *' END`)
	check(t, err)
	check(t, scheduler.Sync(ctx, db))
	n, err := (job.Scheduler{}).Tick(ctx, db)
	check(t, err)
	if n != 2 {
		t.Fatal(n)
	}
	var next []time.Time
	check(t, db.QueryRow(ctx, "SELECT array_agg(next_at ORDER BY task_key) FROM grail_jobs.recurring_tasks").Scan(&next))
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	if len(next) != 2 || !next[0].Equal(start.Add(12*time.Minute)) || !next[1].Equal(start.Add(5*time.Minute)) {
		t.Fatal(next)
	}
}

func TestIdleTrimSchedule(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	s, err := maintenance()
	check(t, err)
	check(t, s.Sync(ctx, db))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now() WHERE task_key='trim_cable'")
	check(t, err)
	n, err := s.Tick(ctx, db)
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
	var skipped bool
	check(t, db.QueryRow(ctx, `SELECT next_at>now() AND NOT EXISTS(SELECT FROM grail_jobs.recurring_executions)
 AND NOT EXISTS(SELECT FROM grail_jobs.pending WHERE queue='campfire.trim_cable')
 FROM grail_jobs.recurring_tasks WHERE task_key='trim_cable'`).Scan(&skipped))
	if !skipped {
		t.Fatal("idle trim did not advance cleanly")
	}
}

func TestMaintenanceFailureReporting(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	s, err := maintenance()
	check(t, err)
	check(t, s.Sync(ctx, db))
	// Simulate a deploy where the trim hook can no longer read the table.
	_, err = db.Exec(ctx, `ALTER TABLE room_connections RENAME TO offline_connections;
 UPDATE grail_jobs.recurring_tasks SET next_at=now()`)
	check(t, err)
	reports := make(chan report.Event, 4)
	ctx = report.WithSubscriber(ctx, "capture", func(_ context.Context, e report.Event) { reports <- e })
	n, err := s.Tick(ctx, db)
	if n != 1 || err == nil || len(reports) != 1 {
		t.Fatal(n, err, len(reports))
	}
	e := <-reports
	if e.Handled || e.Source != "application.solid_queue" || e.Fields["operation"] != "schedule_enqueue" || e.Fields["task"] != "trim_cable" || e.Fields["queue"] != string(trimCable) || e.Fields["scheduled_at"] == "" || !errors.Is(err, e.Err) {
		t.Fatal(e.Fields, e.Err)
	}
	_, err = db.Exec(ctx, "ALTER TABLE offline_connections RENAME TO room_connections")
	check(t, err)
	n, err = s.Tick(ctx, db)
	check(t, err)
	if n != 0 || len(reports) != 0 {
		t.Fatal(n, len(reports))
	}
	var due int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.recurring_tasks WHERE next_at <= now()").Scan(&due))
	if due != 0 {
		t.Fatal("failed task did not recover")
	}
}

// Readiness means both the process registration and the task definitions
// are already visible to another database connection.
func TestMaintenanceLifecycle(t *testing.T) {
	t.Parallel()
	db := database(t)
	s, err := maintenance()
	check(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var ready, exited bool
	s.Lifecycle.Start = []job.ProcessHook{func(ctx context.Context, p job.ProcessInfo) error {
		defer cancel()
		if p.Kind != "scheduler" || p.Name != "campfire-schedules" || p.Concurrency != 2 {
			t.Error(p)
		}
		err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM grail_jobs.processes WHERE id=$1 AND name=$2)
 AND (SELECT count(*) FROM grail_jobs.recurring_tasks WHERE task_key IN ('trim_cable','expire_verifications'))=2`, p.ID, p.Name).Scan(&ready)
		if err != nil {
			t.Error(err)
		}
		return err
	}}
	s.Lifecycle.Exit = []job.ProcessHook{func(ctx context.Context, _ job.ProcessInfo) error { exited = ctx.Err() == nil; return nil }}
	check(t, (job.Supervisor{}).Run(ctx, db, s.Process("campfire-schedules")))
	if !ready || !exited {
		t.Fatal(ready, exited)
	}
	rows, err := job.Processes(t.Context(), db)
	check(t, err)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
}
