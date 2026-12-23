package sqlitejob

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestScheduledProducer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "reports"
	at := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	daily := fmt.Sprintf("0 %d * * *", at.Hour())
	later := at.Add(4 * time.Hour)
	failed := errors.New("failed after insert")
	var calls, commits []int
	p := q.WithEnqueueHook(func(ctx context.Context, tx record.Tx, e *job.Entry[int], next job.Next) error {
		o, ok := job.CurrentOccurrence(ctx)
		if !ok || o.Queue != "reports" || !o.ScheduledAt.Equal(at) {
			t.Fatal(o)
		}
		i := e.Value
		calls = append(calls, i)
		mustOK(t, record.AfterCommit(tx, func() { commits = append(commits, i) }))
		_, err := tx.Exec(ctx, "INSERT INTO audit VALUES(?)", i)
		if err != nil || i == 1 {
			return err
		}
		e.Value *= 10
		e.Options.Priority--
		e.Options.At = later
		e.Options.Concurrency = job.Concurrency{Key: "override"}
		if err := next(ctx); err != nil {
			return err
		}
		if i == 2 {
			return failed
		}
		return nil
	}).Scheduled()
	s := Scheduler{Dynamic: true, BatchSize: 1, Producers: []ScheduledProducer{p}}
	opts := job.Options{Priority: 3}
	for i, key := range []string{"veto", "fail", "ok"} {
		s.Static = append(s.Static, scheduleTask(t, key, daily, i+1, opts))
	}
	task := scheduleTask(t, "dynamic", daily, 4, opts)
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) { return 0, task.Schedule(ctx, tx) })
	mustOK(t, err)
	mustOK(t, s.Sync(ctx, sqlite.Wrap(db)))
	_, err = db.ExecContext(ctx, "CREATE TABLE audit(n integer)")
	mustOK(t, err)
	setDue(t, db, at)
	var events []job.Event
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) { events = append(events, e) })
	n, err := s.Tick(ctx, sqlite.Wrap(db))
	if !errors.Is(err, failed) || n != 2 || !slices.Equal(calls, []int{4, 1, 2, 3}) || !slices.Equal(commits, []int{4, 3}) {
		t.Fatal(n, err, calls, commits)
	}
	if len(events) != 4 || !events[1].Skipped || events[2].JobID != 0 || !errors.Is(events[2].Err, failed) {
		t.Fatal(events)
	}
	var due, audit, stored string
	mustOK(t, other.QueryRowContext(ctx, "SELECT task_key FROM grail_jobs_recurring_tasks WHERE next_at=?", at.UnixMilli()).Scan(&due))
	mustOK(t, other.QueryRowContext(ctx, "SELECT group_concat(n ORDER BY n) FROM audit").Scan(&audit))
	mustOK(t, other.QueryRowContext(ctx, `SELECT group_concat(cast(payload AS integer) ORDER BY cast(payload AS integer))
 FROM grail_jobs_pending p JOIN grail_jobs_recurring_executions r ON r.job_id=p.id
 WHERE priority=2 AND scheduled_at=? AND key_digest IS NOT NULL`, later.UnixMilli()).Scan(&stored))
	if due != "fail" || audit != "3,4" || stored != "30,40" {
		t.Fatal(due, audit, stored)
	}
	_, err = other.ExecContext(ctx, `UPDATE grail_jobs_recurring_tasks AS t SET next_at=r.run_at FROM grail_jobs_recurring_executions AS r WHERE t.task_key=r.task_key`)
	mustOK(t, err)
	calls = nil
	n, err = s.Tick(ctx, sqlite.Wrap(other))
	if !errors.Is(err, failed) || n != 0 || !slices.Equal(calls, []int{2}) {
		t.Fatal(n, err, calls)
	}
}

func TestScheduledProducerBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "reports"
	var mode string
	var retained job.Next
	p := q.WithEnqueueHook(func(ctx context.Context, tx record.Tx, e *job.Entry[int], next job.Next) error {
		retained = next
		switch mode {
		case "panic":
			panic("printer")
		case "batch":
			e.Options.Batch = 1
		case "twice":
			_ = next(ctx)
		case "committed":
			mustOK(t, record.AfterCommit(tx, func() { panic("after commit") }))
		}
		_ = next(ctx)
		return nil
	}).Scheduled()
	for _, ps := range [][]ScheduledProducer{{p, p}, {{}}, {q.WithEnqueueHook(nil).Scheduled()}} {
		if (Scheduler{Producers: ps}).Check() == nil {
			t.Fatal("invalid producer")
		}
	}
	s := Scheduler{Static: []Task{scheduleTask(t, "daily", "@daily", 1, job.Options{})}, Producers: []ScheduledProducer{p}}
	mustOK(t, s.Sync(ctx, sqlite.Wrap(db)))
	setDue(t, db, time.Now().Add(-time.Minute))
	for _, mode = range []string{"panic", "batch", "twice", "committed"} {
		var event job.Event
		n, err := s.Tick(job.WithObserver(ctx, func(_ context.Context, e job.Event) { event = e }), sqlite.Wrap(db))
		want := 0
		if mode == "committed" {
			want = 1
		}
		if err == nil || n != want || event.Err == nil || (event.JobID != 0) != (mode == "committed") {
			t.Fatal(mode, n, err, event)
		}
		if retained(ctx) == nil {
			t.Fatal("next escaped hook")
		}
	}
	checkCounts(t, other, q, job.Stats{Ready: 1})
}

func TestScheduledProducerSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	type link struct{ ID int }
	const q Queue[link] = "reports"
	p := q.WithEnqueueHook(func(ctx context.Context, tx record.Tx, e *job.Entry[link], next job.Next) error {
		if e.Value.ID != 7 {
			t.Fatal(e)
		}
		inner, err := job.WithEnvironment(ctx, job.Environment{Locale: "fr"})
		mustOK(t, err)
		return next(inner)
	}).Scheduled()
	task, err := Recurring("daily", "@daily", Queue[map[string]int](q), map[string]int{"ID": 7, "extra": 9}, job.Options{Concurrency: job.Concurrency{Key: "printer", Limit: 2}})
	mustOK(t, err)
	s := Scheduler{Static: []Task{task}, Producers: []ScheduledProducer{p}}
	mustOK(t, s.Sync(ctx, sqlite.Wrap(db)))
	setDue(t, db, time.Now().Add(-time.Minute))
	rollback := errors.New("outer rollback")
	_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		n, tickErr := s.Tick(ctx, tx)
		if tickErr != nil || n != 1 {
			t.Fatal(n, tickErr)
		}
		return n, rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	checkCounts(t, other, q, job.Stats{})
	tick(t, s, other, 1)
	var extra, capacity int
	var locale string
	mustOK(t, db.QueryRowContext(ctx, `SELECT json_extract(payload,'$.extra'),capacity,json_extract(environment,'$.locale') FROM grail_jobs_pending`).Scan(&extra, &capacity, &locale))
	if extra != 9 || capacity != 2 || locale != "fr" {
		t.Fatal(extra, capacity, locale)
	}
}
