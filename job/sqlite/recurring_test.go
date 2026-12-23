package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/sqlite"
)

func scheduleTask(t *testing.T, key, spec string, v int, opts job.Options) Task {
	t.Helper()
	task, err := Recurring(key, spec, Queue[int]("reports"), v, opts)
	mustOK(t, err)
	return task
}

func setDue(t *testing.T, db *sql.DB, at time.Time) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), "UPDATE grail_jobs_recurring_tasks SET next_at=?", at.UnixMilli())
	mustOK(t, err)
}

func tick(t *testing.T, s Scheduler, db *sql.DB, want int) {
	t.Helper()
	if n, err := s.Tick(t.Context(), sqlite.Wrap(db)); err != nil || n != want {
		t.Fatal(n, err)
	}
}

func TestRecurringClaims(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	s := Scheduler{CatchUp: true, Static: []Task{scheduleTask(t, "daily", "0 9 * * *", 1, job.Options{Priority: -3})}}
	mustOK(t, s.Sync(ctx, sqlite.Wrap(db)))
	at := time.Date(2025, 1, 1, 9, 0, 0, 0, time.UTC)
	setDue(t, db, at)
	mustOK(t, s.Sync(ctx, sqlite.Wrap(other)))
	var events []job.Event
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) { events = append(events, e) })
	rollback := errors.New("rollback")
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		n, err := s.Tick(ctx, tx)
		if n != 1 || err != nil {
			t.Fatal(n, err)
		}
		checkCountsContext(t, ctx, other, Queue[int]("reports"), job.Stats{})
		return n, rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	// Both schedulers read exactly the same page before either writes.
	a, err := s.page(ctx, db, 0, 0, 0, 1)
	mustOK(t, err)
	b, err := s.page(ctx, other, 0, 0, 0, 1)
	mustOK(t, err)
	if len(a.tasks) != 1 || len(b.tasks) != 1 || a.tasks[0] != b.tasks[0] {
		t.Fatal(a, b)
	}
	commit := func(db *sql.DB) transaction {
		return func(run func(*sqlite.Tx) (int64, error)) (int64, error) { return sqlite.Transaction(ctx, db, run) }
	}
	id, err := a.tasks[0].enqueue(ctx, db, commit(db), ScheduledProducer{})
	if id == 0 || err != nil {
		t.Fatal(id, err)
	}
	lost, err := b.tasks[0].enqueue(ctx, other, commit(other), ScheduledProducer{})
	if lost != 0 || err != nil {
		t.Fatal(lost, err)
	}
	if len(events) != 3 || !events[0].InTransaction || events[0].JobID == 0 || events[1].InTransaction || events[1].JobID != id || events[1].Skipped || !events[2].Skipped || events[2].JobID != 0 {
		t.Fatal(events)
	}
	for _, e := range events {
		if e.Kind != job.EnqueueRecurring || e.TaskKey != "daily" || e.Queue != "reports" || !e.ScheduledAt.Equal(at) || e.Err != nil {
			t.Fatal(e)
		}
	}
	var stored int64
	mustOK(t, db.QueryRowContext(t.Context(), "SELECT job_id FROM grail_jobs_recurring_executions").Scan(&stored))
	if stored != id {
		t.Fatal(stored, id)
	}
	tasks, err := jobadmin.RecurringTasks(ctx, sqlite.Wrap(other))
	mustOK(t, err)
	if len(tasks) != 1 || tasks[0].LastRun == nil || !tasks[0].LastRun.Equal(at) || !tasks[0].NextRun.Equal(at.Add(24*time.Hour)) || tasks[0].Priority != -3 {
		t.Fatal(tasks)
	}
	cutoff := at.Add(time.Millisecond)
	if n, clearRecurringErr := jobadmin.ClearRecurring(ctx, sqlite.Wrap(db), cutoff, 1); n != 0 || clearRecurringErr != nil {
		t.Fatal(n, clearRecurringErr)
	}
	c, err := Queue[int]("reports").clearReady(ctx, db)
	if c != 1 || err != nil {
		t.Fatal(c, err)
	}
	setDue(t, db, at)
	tick(t, s, other, 0)
	if n, err := jobadmin.ClearRecurring(ctx, sqlite.Wrap(db), at, 1); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := jobadmin.ClearRecurring(ctx, sqlite.Wrap(db), cutoff, 1); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	setDue(t, db, at)
	tick(t, s, other, 1)
}

func TestRecurringClockRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	task := scheduleTask(t, "daily", "30 1 * * *", 1, job.Options{})
	s := Scheduler{CatchUp: true, TimeZone: "Eastern Time (US & Canada)", Static: []Task{task}}
	mustOK(t, s.Sync(ctx, sqlite.Wrap(db)))
	first := time.Date(2025, 11, 2, 5, 30, 0, 0, time.UTC)
	setDue(t, db, first)
	for i, delta := range []time.Duration{time.Hour, 25 * time.Hour, 49 * time.Hour} {
		s.Static[0] = scheduleTask(t, "daily", task.Expression(), i+2, job.Options{})
		mustOK(t, s.Sync(ctx, sqlite.Wrap(other)))
		tick(t, s, other, 1)
		tasks, err := jobadmin.RecurringTasks(ctx, sqlite.Wrap(db))
		mustOK(t, err)
		if len(tasks) != 1 || !tasks[0].NextRun.Equal(first.Add(delta)) {
			t.Fatal(i, tasks)
		}
		db, other = other, db
	}
	var payloads string
	mustOK(t, db.QueryRowContext(ctx, "SELECT group_concat(payload,',' ORDER BY id) FROM grail_jobs_pending").Scan(&payloads))
	if payloads != "2,3,4" {
		t.Fatal(payloads)
	}
}

func TestDynamicSchedule(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)
	dynamic := scheduleTask(t, "dynamic", "@daily", 2, job.Options{})
	create := func() error {
		_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (bool, error) { return true, dynamic.Schedule(ctx, tx) })
		return err
	}
	mustOK(t, create())
	if create() == nil {
		t.Fatal("duplicate succeeded")
	}
	s := Scheduler{CatchUp: true, Static: []Task{scheduleTask(t, "first", "@hourly", 1, job.Options{}), dynamic}}
	// A static check cannot see the dynamic task already stored.
	mustOK(t, s.Check())
	if s.Sync(ctx, records) == nil {
		t.Fatal("static replaced dynamic")
	}
	tasks, err := jobadmin.RecurringTasks(ctx, records)
	mustOK(t, err)
	if len(tasks) != 1 || !tasks[0].Dynamic {
		t.Fatal(tasks)
	}
	s.Static = []Task{}
	mustOK(t, s.Sync(ctx, records))
	setDue(t, db, time.Unix(0, 0))
	tick(t, s, db, 0)
	s.Dynamic = true
	tick(t, s, db, 1)
	mustOK(t, Unschedule(ctx, records, "dynamic"))
	if !errors.Is(Unschedule(ctx, records, "dynamic"), sql.ErrNoRows) {
		t.Fatal("unknown schedule")
	}
	checkCounts(t, db, Queue[int]("reports"), job.Stats{Ready: 1})
}

func TestRecurringFailureIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	s := Scheduler{CatchUp: true, BatchSize: 1}
	for i, key := range []string{"bad", "good", "later"} {
		s.Static = append(s.Static, scheduleTask(t, key, "@daily", i, job.Options{}))
	}
	mustOK(t, s.Sync(ctx, sqlite.Wrap(db)))
	setDue(t, db, time.Unix(0, 0))
	_, err := db.ExecContext(ctx, `CREATE TRIGGER fail_marker BEFORE INSERT ON grail_jobs_recurring_executions WHEN new.task_key='bad'
 BEGIN SELECT RAISE(ABORT,'marker error'); END;
 CREATE TRIGGER add_late AFTER INSERT ON grail_jobs_recurring_executions WHEN new.task_key='good'
 BEGIN INSERT INTO grail_jobs_recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority)
 VALUES ('added',0,'@daily',0,'reports',x'31',0); END`)
	mustOK(t, err)
	var events []job.Event
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) { events = append(events, e) })
	n, err := s.Tick(ctx, sqlite.Wrap(db))
	if len(events) != 3 || events[0].Err == nil || events[0].JobID != 0 || events[0].Skipped || events[1].JobID == 0 || events[2].JobID == 0 {
		t.Fatal(events)
	}
	if n != 2 || err == nil || !strings.Contains(err.Error(), "marker error") {
		t.Fatal(n, err)
	}
	checkCounts(t, other, Queue[int]("reports"), job.Stats{Ready: 2})
	tasks, err := jobadmin.RecurringTasks(ctx, sqlite.Wrap(other))
	mustOK(t, err)
	if len(tasks) != 4 {
		t.Fatal(tasks)
	}
	for _, task := range tasks {
		due := task.Key == "bad" || task.Key == "added"
		if (task.LastRun == nil) != due || task.NextRun.Equal(time.Unix(0, 0)) != due {
			t.Fatal(task)
		}
	}
	_, err = db.ExecContext(ctx, "DROP TRIGGER fail_marker; DROP TRIGGER add_late")
	mustOK(t, err)
	tick(t, s, other, 4)
}

func TestRecurringConflict(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)
	opts := job.Options{Concurrency: job.Concurrency{Group: "keys", Key: "one", DiscardOnConflict: true}}
	mustOK(t, Queue[int]("other").SubmitWith(ctx, records, 7, opts))
	s := Scheduler{CatchUp: true, Static: []Task{scheduleTask(t, "daily", "@daily", 1, opts)}}
	mustOK(t, s.Sync(ctx, records))
	setDue(t, db, time.Unix(0, 0))
	tick(t, s, db, 0)
	tasks, err := jobadmin.RecurringTasks(ctx, records)
	mustOK(t, err)
	if len(tasks) != 1 || tasks[0].LastRun != nil || tasks[0].NextRun.Unix() != 86400 {
		t.Fatal(tasks)
	}
	checkCounts(t, db, Queue[int]("reports"), job.Stats{})
}

func TestRecurringRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, other := openQueue(t)
	s := Scheduler{CatchUp: true, Static: []Task{scheduleTask(t, "daily", "@daily", 1, job.Options{})}, Interval: time.Millisecond}
	mustOK(t, s.Sync(ctx, sqlite.Wrap(db)))
	setDue(t, db, time.Unix(0, 0))
	_, err := db.ExecContext(ctx, `CREATE TRIGGER reject BEFORE INSERT ON grail_jobs_pending
 WHEN EXISTS(SELECT 1 FROM grail_jobs_pending) BEGIN SELECT RAISE(ABORT,'full'); END`)
	mustOK(t, err)
	var caught error
	s.OnError = func(err error) { caught = err; cancel() }
	mustOK(t, s.Run(ctx, sqlite.Wrap(other)))
	if caught == nil || !strings.Contains(caught.Error(), "full") {
		t.Fatal(caught)
	}
	checkCounts(t, db, Queue[int]("reports"), job.Stats{Ready: 1})
}

func TestConcurrentSchedulers(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, other := openQueue(t)
	s := Scheduler{CatchUp: true, Static: []Task{scheduleTask(t, "reports", "@daily", 1, job.Options{})}}
	mustOK(t, s.Sync(ctx, sqlite.Wrap(db)))
	setDue(t, db, time.Unix(0, 0))
	// Both readers finish their page before either writer can advance it.
	type result struct {
		err error
		n   int
	}
	ready := make(chan struct{}, 2)
	start := make(chan struct{})
	results := make(chan result, 2)
	events := make(chan job.Event, 2)
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		select {
		case events <- e:
		default:
			t.Errorf("extra scheduler event %+v", e)
		}
	})
	for _, pool := range []*sql.DB{db, other} {
		_, err := pool.ExecContext(ctx, "PRAGMA busy_timeout=5000")
		mustOK(t, err)
		go func() {
			n, err := s.tick(ctx, pool, func(run func(*sqlite.Tx) (int64, error)) (int64, error) {
				ready <- struct{}{}
				select {
				case <-ctx.Done():
					return 0, ctx.Err()
				case <-start:
					return sqlite.Transaction(ctx, pool, run)
				}
			})
			results <- result{n: n, err: err}
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case r := <-results:
			t.Fatal("reader stopped early", r)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(start)
	var total int
	for range 2 {
		r := <-results
		mustOK(t, r.err)
		total += r.n
	}
	if len(events) != 2 {
		t.Fatal(len(events))
	}
	a, b := <-events, <-events
	if a.Skipped == b.Skipped || a.Err != nil || b.Err != nil || a.Skipped != (a.JobID == 0) || b.Skipped != (b.JobID == 0) {
		t.Fatal(a, b)
	}
	if total != 1 {
		t.Fatal(total)
	}
	checkCounts(t, db, Queue[int]("reports"), job.Stats{Ready: 1})
}

func TestRecurringValidation(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	const q Queue[int] = "reports"
	for _, v := range []struct {
		key, spec string
		opts      job.Options
	}{
		{"", "@daily", job.Options{}}, {"bad\x00key", "@daily", job.Options{}}, {"x", "", job.Options{}}, {"x", "@daily", job.Options{At: time.Now()}}, {"x", "@daily", job.Options{Concurrency: job.Concurrency{Limit: 3}}},
	} {
		if _, err := Recurring(v.key, v.spec, q, 1, v.opts); err == nil {
			t.Fatal(v)
		}
	}
	task := scheduleTask(t, "daily", "@daily", 1, job.Options{})
	for _, s := range []Scheduler{{Interval: -1}, {BatchSize: -1}, {Static: []Task{task, task}}, {Static: []Task{task}, TimeZone: "missing/zone"}} {
		problem := s.Check()
		if err := s.Sync(ctx, records); err == nil || problem == nil || err.Error() != problem.Error() {
			t.Fatalf("check %v, sync %v", problem, err)
		}
	}
	s := Scheduler{CatchUp: true, Static: []Task{task}}
	mustOK(t, s.Sync(ctx, records))
	mustOK(t, (Scheduler{CatchUp: true}).Sync(ctx, records))
	tasks, err := jobadmin.RecurringTasks(ctx, records)
	mustOK(t, err)
	if len(tasks) != 1 {
		t.Fatal(tasks)
	}
	if _, err := jobadmin.ClearRecurring(ctx, records, time.Time{}, 1); err == nil {
		t.Fatal("missing cutoff")
	}
}
