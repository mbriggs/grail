package job

import (
	"context"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
)

func (e engine) sql(postgres, sqlite string) string {
	if e.name != "postgres" {
		return sqlite
	}
	return postgres
}

// addRun records a scheduled run some days ago, whose job is gone unless id is one that
// still exists.
func addRun(t *testing.T, e engine, db record.DB, key string, days int, id int64) {
	t.Helper()
	at := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	var err error
	if e.name != "postgres" {
		_, err = db.Exec(t.Context(), "INSERT INTO grail_jobs_recurring_executions VALUES (?,?,?)", key, at.UnixMilli(), id)
	} else {
		_, err = db.Exec(t.Context(), "INSERT INTO grail_jobs.recurring_executions VALUES ($1,$2,$3)", key, at, id)
	}
	check(t, err)
}

func runs(t *testing.T, e engine, db record.DB, key string) (n int) {
	t.Helper()
	check(t, record.ScanRow(t.Context(), db, e.sql("SELECT count(*) FROM grail_jobs.recurring_executions WHERE task_key=$1",
		"SELECT count(*) FROM grail_jobs_recurring_executions WHERE task_key=?"), []any{key}, &n))
	return n
}

func TestSchedulerClearsOldRuns(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		s := Scheduler{Static: []Task{lane(t, "yearly", Options{}), lane(t, "nightly", Options{}), lane(t, "stuck", Options{})}, BatchSize: 2}
		check(t, s.Sync(ctx, db))
		live, admitted, err := s.RunNow(ctx, db, "stuck")
		check(t, err)
		if !admitted {
			t.Fatal("no job")
		}
		addRun(t, e, db, "yearly", 700, -1)
		addRun(t, e, db, "yearly", 335, -1)
		addRun(t, e, db, "nightly", 40, -1)
		addRun(t, e, db, "nightly", 29, -1)
		addRun(t, e, db, "stuck", 50, live)
		addRun(t, e, db, "stuck", 1, -1)
		addRun(t, e, db, "removed", 60, -1)

		start := time.Now()
		all := s
		all.KeepRuns = -1
		check(t, all.runClearer().tick(ctx, db, start))
		if n := runs(t, e, db, "yearly"); n != 2 {
			t.Fatal("deleted a run that it was told to keep", n)
		}
		old := s.runClearer()
		// Six are old enough to look at, two to a page. Those that stay count too, so a page
		// never searches past them. Then it waits an hour.
		for range 4 {
			before := old.mark
			check(t, old.tick(ctx, db, start))
			if old.cutoff.IsZero() != old.next.After(start) || !old.mark.At.After(before.At) {
				t.Fatal("didn't move on", before, old)
			}
			if old.next.After(start) {
				break
			}
		}
		if !old.next.After(start) {
			t.Fatal("never finished")
		}
		for key, want := range map[string]int{"yearly": 1, "nightly": 1, "stuck": 2, "removed": 0} {
			if n := runs(t, e, db, key); n != want {
				t.Errorf("%s has %d runs, not %d", key, n, want)
			}
		}
		if last := taskStatus(t, db, "yearly").LastRun; last == nil || time.Since(*last) > 336*24*time.Hour {
			t.Error("lost the last run", last)
		}
		addRun(t, e, db, "removed", 60, -1)
		check(t, old.tick(ctx, db, start.Add(59*time.Minute)))
		if runs(t, e, db, "removed") != 1 {
			t.Error("didn't wait")
		}
		check(t, old.tick(ctx, db, start.Add(time.Hour)))
		if runs(t, e, db, "removed") != 0 {
			t.Error("didn't look again after an hour")
		}
	})
}

// Run does the clearing, without the application's help.
func TestSchedulerRunClearsOldRuns(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		addRun(t, e, db, "removed", 8, -1)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- Scheduler{Static: []Task{}, Interval: time.Millisecond, KeepRuns: 7 * 24 * time.Hour}.Run(ctx, db)
		}()
		for deadline := time.Now().Add(10 * time.Second); runs(t, e, db, "removed") != 0; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Error("still there")
				break
			}
		}
		cancel()
		check(t, <-done)
	})
}

// A transaction can add a task long after it began. The task isn't late already.
func TestTaskRegisteredLateInTransaction(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		ctx := t.Context()
		task := lane(t, "added", Options{})
		var before time.Time
		check(t, db.Transaction(ctx, func(tx record.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT 1"); err != nil {
				return err
			}
			time.Sleep(50 * time.Millisecond)
			before = time.Now().Truncate(time.Millisecond)
			return task.Schedule(ctx, tx)
		}))
		if at := taskStatus(t, db, "added").RegisteredAt; at.Before(before) {
			t.Fatalf("registered at %v, before %v", at, before)
		}
	})
}

// A task that never succeeds is late from when it was added.
func TestTaskRegisteredAt(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		s := Scheduler{Static: []Task{lane(t, "prune", Options{})}}
		check(t, s.Sync(ctx, db))
		if at := taskStatus(t, db, "prune").RegisteredAt; time.Since(at).Abs() > time.Minute {
			t.Fatal(at)
		}
		_, err := db.Exec(ctx, e.sql("UPDATE grail_jobs.recurring_tasks SET registered_at=to_timestamp(1000)", "UPDATE grail_jobs_recurring_tasks SET registered_at=1000000"))
		check(t, err)
		// Later syncs, even with another schedule, keep it. A task that comes back starts over.
		s.Static = []Task{lane(t, "prune", Options{Priority: 4})}
		check(t, s.Sync(ctx, db))
		if at := taskStatus(t, db, "prune").RegisteredAt; !at.Equal(time.Unix(1000, 0)) {
			t.Fatal(at)
		}
		check(t, Scheduler{Static: []Task{}}.Sync(ctx, db))
		check(t, s.Sync(ctx, db))
		status := taskStatus(t, db, "prune")
		if time.Since(status.RegisteredAt).Abs() > time.Minute {
			t.Fatal(status.RegisteredAt)
		}
	})
}
