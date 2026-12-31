package job

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	pgtest "github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

const lanes Queue[string] = "lanes"

func lane(t *testing.T, key string, opts Options) Task {
	t.Helper()
	task, err := Recurring(key, "0 4 * * *", lanes, key, opts)
	check(t, err)
	return task
}

func taskStatus(t *testing.T, db record.DB, key string) jobadmin.TaskStatus {
	t.Helper()
	return taskStatusIn(t.Context(), t, db, key)
}

func taskStatusIn(ctx context.Context, t *testing.T, db record.DB, key string) jobadmin.TaskStatus {
	t.Helper()
	tasks, err := jobadmin.RecurringTasks(ctx, db)
	check(t, err)
	i := slices.IndexFunc(tasks, func(s jobadmin.TaskStatus) bool { return s.Key == key })
	if i < 0 {
		t.Fatal("no task", key)
	}
	return tasks[i]
}

// Only a job that did its work counts, whoever queued it.
func TestTaskSuccess(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		s := Scheduler{Static: []Task{lane(t, "prune", Options{})}}
		check(t, s.Sync(ctx, db))
		var fail error
		broken, dropped, handled := errors.New("broken"), errors.New("dropped"), errors.New("handled")
		running := false
		runner := Runner[string]{Queue: lanes, Attempts: 1, Rules: []Rule[string]{
			{Match: func(err error) bool { return errors.Is(err, dropped) }, Discard: true},
			{Name: "handled", Match: func(err error) bool { return errors.Is(err, handled) }, Handle: func(context.Context, record.Tx, *string, Stop) error { return nil }},
		}, AroundPerform: func(ctx context.Context, _ record.Tx, _ *string, next Next) error {
			if errors.Is(fail, ErrAborted) {
				return nil
			}
			return next(ctx)
		}}
		handlers := map[string]Handler{
			"outside": runner.Handle(func(ctx context.Context, _ int64, _ string) error {
				running = taskStatusIn(ctx, t, db, "prune").Running
				return fail
			}),
			"transaction": runner.HandleTx(func(context.Context, record.Tx, int64, string) error { return fail }),
		}
		for name, handler := range handlers {
			poll, err := handler.Poll(db)
			check(t, err)
			was := taskStatus(t, db, "prune").LastSuccess
			for _, fail = range []error{dropped, handled, ErrAborted, broken} {
				id, ok, runErr := s.RunNow(ctx, db, "prune")
				if runErr != nil || !ok || id == 0 {
					t.Fatal(id, ok, runErr)
				}
				_, _ = poll(ctx)
				if got := taskStatus(t, db, "prune"); !sameTime(got.LastSuccess, was) || got.Running || got.LastRun != nil {
					t.Fatalf("%s: %v counted: %+v", name, fail, got)
				}
			}
			// A failure that someone retries still belongs to its task.
			failures, err := lanes.Failures(ctx, db, 0, 10)
			check(t, err)
			if len(failures) != 1 {
				t.Fatal(failures)
			}
			_, err = lanes.Retry(ctx, db, failures[0].ID)
			check(t, err)
			fail = nil
			work(t, poll)
			after := taskStatus(t, db, "prune").LastSuccess
			if after == nil || was != nil && after.Before(*was) || time.Since(*after).Abs() > time.Minute {
				t.Fatalf("%s: %v then %v", name, was, after)
			}
		}
		if !running {
			t.Error("a run in progress wasn't reported")
		}

		_, err := db.Exec(ctx, e.overdue)
		check(t, err)
		n, err := s.Tick(ctx, db)
		if n != 1 || err != nil {
			t.Fatal(n, err)
		}
		before := *taskStatus(t, db, "prune").LastSuccess
		time.Sleep(2 * time.Millisecond) // SQLite keeps milliseconds.
		poll, err := handlers["outside"].Poll(db)
		check(t, err)
		work(t, poll)
		got := taskStatus(t, db, "prune")
		if !got.LastSuccess.After(before) || got.LastRun == nil {
			t.Fatal(before, got)
		}
		next, err := got.Next(time.Date(2026, 1, 2, 5, 0, 0, 0, time.UTC))
		if want := time.Date(2026, 1, 3, 4, 0, 0, 0, time.UTC); err != nil || !next.Equal(want) {
			t.Fatal(next, err)
		}

		// A task that comes back starts over, even with a job left from before.
		if _, ok, runErr := s.RunNow(ctx, db, "prune"); !ok || runErr != nil {
			t.Fatal(ok, runErr)
		}
		check(t, Scheduler{Static: []Task{}}.Sync(ctx, db))
		check(t, s.Sync(ctx, db))
		work(t, poll)
		if got := taskStatus(t, db, "prune"); got.LastSuccess != nil {
			t.Fatal("remembered a removed task", got)
		}
	})
}

func sameTime(a, b *time.Time) bool { return a == b || a != nil && b != nil && a.Equal(*b) }

func work(t *testing.T, poll Poll) {
	t.Helper()
	if worked, err := poll(t.Context()); !worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestRunNow(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		ctx := t.Context()
		drop := Options{Priority: -4, Concurrency: Concurrency{Key: "one", OnConflict: Discard}}
		wait := Options{Concurrency: Concurrency{Key: "two"}}
		s := Scheduler{Static: []Task{lane(t, "drop", drop), lane(t, "wait", wait)}}
		check(t, s.Sync(ctx, db))
		next := taskStatus(t, db, "drop").NextRun
		var events []Event
		watched := WithObserver(ctx, func(_ context.Context, e Event) {
			if e.Kind == EnqueueRecurring {
				events = append(events, e)
			}
		})
		first, ok, err := s.RunNow(watched, db, "drop")
		if first == 0 || !ok || err != nil {
			t.Fatal(first, ok, err)
		}
		if id, admitted, runErr := s.RunNow(watched, db, "drop"); id != 0 || admitted || runErr != nil {
			t.Fatal("a conflict was admitted", id, admitted, runErr)
		}
		if len(events) != 2 || events[0].JobID != first || events[0].Skipped || !events[1].Skipped || events[1].TaskKey != "drop" {
			t.Fatal(events)
		}
		for range 2 {
			if id, admitted, runErr := s.RunNow(ctx, db, "wait"); id == 0 || !admitted || runErr != nil {
				t.Fatal("a job that may wait was dropped", id, admitted, runErr)
			}
		}
		if stats, statErr := lanes.Stats(ctx, db); statErr != nil || stats.Ready != 2 || stats.Blocked != 1 {
			t.Fatal(stats, statErr)
		}
		if _, _, missing := s.RunNow(ctx, db, "missing"); !errors.Is(missing, sql.ErrNoRows) {
			t.Fatal(err)
		}
		if got := taskStatus(t, db, "drop"); !got.NextRun.Equal(next) || got.LastRun != nil {
			t.Fatal("moved the schedule", next, got)
		}
		var ran []string
		poll, err := lanes.Handle(func(ctx context.Context, _ int64, key string) error {
			e, _ := Current(ctx)
			ran = append(ran, key)
			if key == "drop" && e.Priority != -4 {
				t.Error("lost the priority", e)
			}
			return nil
		}).Poll(db)
		check(t, err)
		for range 3 {
			work(t, poll)
		}
		if !slices.Equal(ran, []string{"drop", "wait", "wait"}) {
			t.Fatal(ran)
		}

		// The caller's transaction decides, and producers edit or refuse the job.
		undo := errors.New("undo")
		if err := db.Transaction(ctx, func(tx record.Tx) error {
			if _, ok, err := s.RunNow(ctx, tx, "drop"); !ok || err != nil {
				t.Fatal(ok, err)
			}
			return undo
		}); !errors.Is(err, undo) {
			t.Fatal(err)
		}
		refuse := false
		s.Producers = []ScheduledProducer{lanes.WithEnqueueHook(func(ctx context.Context, _ record.Tx, e *Entry[string], next Next) error {
			if o, ok := CurrentOccurrence(ctx); !ok || o.TaskKey != "drop" || time.Since(o.ScheduledAt).Abs() > time.Minute {
				t.Error("no occurrence", o)
			}
			if refuse {
				return nil
			}
			e.Value += " by hand"
			return next(ctx)
		}).Scheduled()}
		if _, ok, err := s.RunNow(ctx, db, "drop"); !ok || err != nil {
			t.Fatal(ok, err)
		}
		work(t, poll)
		refuse = true
		if id, ok, err := s.RunNow(ctx, db, "drop"); id != 0 || ok || err != nil {
			t.Fatal(id, ok, err)
		}
		if ran[len(ran)-1] != "drop by hand" || taskStatus(t, db, "drop").LastSuccess == nil {
			t.Fatal(ran)
		}
	})
}

// A paused job isn't done, and an observer doesn't change what is kept.
func TestTaskSuccessObservedContinuation(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		finished := 0
		ctx := WithObserver(t.Context(), func(_ context.Context, e Event) {
			if e.Err == nil {
				finished++
			}
		})
		s := Scheduler{Static: []Task{lane(t, "steps", Options{})}}
		check(t, s.Sync(ctx, db))
		if _, ok, err := s.RunNow(ctx, db, "steps"); !ok || err != nil {
			t.Fatal(ok, err)
		}
		poll, err := Runner[string]{Queue: lanes, Resume: &ResumePolicy[string]{}}.HandleTx(func(ctx context.Context, _ record.Tx, _ int64, _ string) error {
			return RunCursor(ctx, Step{Name: "count"}, 1, func(c *Cursor[int]) error {
				if c.Value() == 1 {
					return c.Pause(2)
				}
				return nil
			})
		}).Poll(db)
		check(t, err)
		for i := range 2 {
			if got := taskStatus(t, db, "steps"); got.LastSuccess != nil {
				t.Fatal("counted a pause", i)
			}
			due := "UPDATE grail_jobs.pending SET available_at=now()"
			if e.name == "sqlite" {
				due = "UPDATE grail_jobs_pending SET available_at=1000"
			}
			_, dueErr := db.Exec(ctx, due)
			check(t, dueErr)
			worked, pollErr := poll(ctx)
			if !worked || pollErr != nil {
				t.Fatal(worked, pollErr)
			}
		}
		if got := taskStatus(t, db, "steps"); got.LastSuccess == nil || finished == 0 {
			t.Fatal(got, finished)
		}
	})
}

// A hook's own failure is reported, and so is a task that it removes.
func TestRunNowHookFailure(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		forget := "DELETE FROM grail_jobs.recurring_tasks"
		if e.name == "sqlite" {
			forget = "DELETE FROM grail_jobs_recurring_tasks"
		}
		var events []Event
		ctx := WithObserver(t.Context(), func(_ context.Context, e Event) { events = append(events, e) })
		s := Scheduler{Static: []Task{lane(t, "report", Options{})}}
		check(t, s.Sync(ctx, db))
		s.Concurrency = 4 // Only Tick needs a pool for this.
		remove := false
		s.Producers = []ScheduledProducer{lanes.WithEnqueueHook(func(ctx context.Context, tx record.Tx, _ *Entry[string], next Next) error {
			if !remove {
				return sql.ErrNoRows
			}
			if _, err := tx.Exec(ctx, forget); err != nil {
				return err
			}
			return next(ctx)
		}).Scheduled()}
		for _, remove = range []bool{false, true} {
			events = nil
			check(t, db.Transaction(ctx, func(tx record.Tx) error {
				if id, ok, err := s.RunNow(ctx, tx, "report"); id != 0 || ok || !errors.Is(err, sql.ErrNoRows) {
					t.Error(remove, id, ok, err)
				}
				return nil
			}))
			if len(events) != 1 || events[0].Err == nil || events[0].Skipped || events[0].Queue != "lanes" {
				t.Fatal(remove, events)
			}
		}
		taskStatus(t, db, "report") // The hook's removal was undone.
	})
}

// HandleTx locks its job, so it is still at work when its claim has run out.
func TestTaskRunningInTransaction(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		page := db
		if e.name == "sqlite" { // A worker and a page have connections of their own.
			worker, reader := openQueue(t)
			db, page = sqlite.Wrap(worker), sqlite.Wrap(reader)
		}
		s := Scheduler{Static: []Task{lane(t, "long", Options{}), lane(t, "other", Options{})}}
		check(t, s.Sync(ctx, db))
		if _, ok, err := s.RunNow(ctx, db, "long"); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if taskStatus(t, db, "long").Running {
			t.Fatal("a waiting job was running")
		}
		if e.name == "postgres" { // Another transaction that holds the row isn't a worker.
			check(t, db.Transaction(ctx, func(tx record.Tx) error {
				_, lockErr := tx.Exec(ctx, "UPDATE grail_jobs.pending SET priority=priority")
				if taskStatusIn(ctx, t, page, "long").Running {
					t.Error("a locked job was running")
				}
				return lockErr
			}))
		}
		started, release := make(chan struct{}), make(chan struct{})
		poll, err := lanes.HandleTx(func(context.Context, record.Tx, int64, string) error {
			close(started)
			<-release
			return nil
		}).Poll(db)
		check(t, err)
		done := make(chan error, 1)
		expired := ctx
		if e.name == "postgres" {
			expired = WithObserver(ctx, func(_ context.Context, e Event) {
				if e.Kind == Claim {
					_, updateErr := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
					check(t, updateErr)
				}
			})
		}
		go func() { _, pollErr := poll(expired); done <- pollErr }()
		<-started
		during, other := taskStatus(t, page, "long").Running, taskStatus(t, page, "other").Running
		close(release)
		check(t, <-done)
		if !during || other || taskStatus(t, db, "long").Running {
			t.Fatal(during, other)
		}
	})
}

// Sync can't change a task halfway through, and a pool isn't needed for one task.
func TestRunNowHoldsTask(t *testing.T) {
	t.Parallel()
	db := engines()[0].open(t)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	const moved Queue[string] = "moved"
	before, err := Recurring("report", "0 4 * * *", lanes, "old", Options{})
	check(t, err)
	after, err := Recurring("report", "0 4 * * *", moved, "new", Options{})
	check(t, err)
	check(t, Scheduler{Static: []Task{before}}.Sync(ctx, db))
	synced := make(chan error, 1)
	s := Scheduler{Concurrency: 4, Producers: []ScheduledProducer{lanes.WithEnqueueHook(func(hookCtx context.Context, _ record.Tx, _ *Entry[string], next Next) error {
		go func() { synced <- Scheduler{Static: []Task{after}}.Sync(ctx, db) }()
		for waiting := false; !waiting; {
			if queryErr := record.ScanRow(hookCtx, db, "SELECT EXISTS(SELECT FROM pg_locks WHERE NOT granted AND relation='grail_jobs.recurring_tasks'::regclass)", nil, &waiting); queryErr != nil {
				return queryErr
			}
		}
		return next(hookCtx)
	}).Scheduled()}}
	var id int64
	check(t, db.Transaction(ctx, func(tx record.Tx) error {
		var ok bool
		var runErr error
		id, ok, runErr = s.RunNow(ctx, tx, "report")
		if !ok {
			t.Error("not admitted")
		}
		return runErr
	}))
	check(t, <-synced)
	found, err := Find(ctx, db, id)
	check(t, err)
	if len(found) != 1 || found[0].Queue != "lanes" || taskStatus(t, db, "report").Queue != "moved" {
		t.Fatal(found)
	}
}

// A job that finishes while its task is removed leaves nothing for the next one.
func TestTaskSuccessAfterRemoval(t *testing.T) {
	t.Parallel()
	db := engines()[0].open(t)
	ctx := t.Context()
	s := Scheduler{Static: []Task{lane(t, "gone", Options{})}}
	check(t, s.Sync(ctx, db))
	poll, err := lanes.HandleTx(func(context.Context, record.Tx, int64, string) error { return nil }).Poll(db)
	check(t, err)
	_, _, err = s.RunNow(ctx, db, "gone")
	check(t, err)
	work(t, poll) // The next job removes this success, and Sync shouldn't wait for it.
	_, _, err = s.RunNow(ctx, db, "gone")
	check(t, err)
	check(t, db.Transaction(ctx, func(tx record.Tx) error {
		nested, pollErr := lanes.HandleTx(func(context.Context, record.Tx, int64, string) error { return nil }).Poll(tx)
		check(t, pollErr)
		if worked, workErr := nested(ctx); !worked || workErr != nil {
			t.Error(worked, workErr)
		}
		if !taskStatusIn(ctx, t, db, "gone").Running {
			t.Error("a job in a caller's open transaction wasn't running")
		}
		return Scheduler{Static: []Task{}}.Sync(ctx, db)
	}))
	check(t, s.Sync(ctx, db))
	if got := taskStatus(t, db, "gone"); got.LastSuccess != nil {
		t.Fatal(got)
	}
	_, _, err = s.RunNow(ctx, db, "gone")
	check(t, err)
	work(t, poll)
	check(t, Scheduler{Static: []Task{}}.Sync(ctx, db))
	var left int
	check(t, record.ScanRow(ctx, db, "SELECT count(*) FROM grail_jobs.task_successes", nil, &left))
	if left != 0 {
		t.Fatal("left", left)
	}
}

// An earlier scheduler that is queueing a job holds up the migration, and both finish.
func TestTaskSuccessMigrationOrder(t *testing.T) {
	t.Parallel()
	db := pgtest.Postgres(t)
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	check(t, r.To(ctx, 10))
	_, err := db.Exec(ctx, "INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict) VALUES('old',false,'@every 1h',now(),'lanes','1',0,false)")
	check(t, err)
	done := make(chan error, 1)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, txErr := tx.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now()+interval '1 hour'"); txErr != nil {
			return txErr
		}
		go func() { done <- r.Migrate(ctx) }()
		for waiting := false; !waiting; {
			if scanErr := db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_locks WHERE NOT granted AND relation='grail_jobs.recurring_tasks'::regclass)").Scan(&waiting); scanErr != nil {
				return scanErr
			}
		}
		_, txErr := tx.Exec(ctx, "INSERT INTO grail_jobs.pending(queue,payload) VALUES('lanes','1')")
		return txErr
	}))
	check(t, <-done)
}

// Jobs of one task finish while the scheduler queues more, with a shared key.
func TestTaskSuccessContention(t *testing.T) {
	t.Parallel()
	db := engines()[0].open(t)
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	s := Scheduler{Static: []Task{lane(t, "busy", Options{Concurrency: Concurrency{Key: "busy", Limit: 4}})}}
	check(t, s.Sync(ctx, db))
	poll, err := lanes.HandleTx(func(context.Context, record.Tx, int64, string) error { return nil }).Poll(db)
	check(t, err)
	const each = 40
	var group, producers sync.WaitGroup
	queued := make(chan struct{})
	var worked atomic.Int64
	for range 2 {
		producers.Go(func() {
			for range each {
				if _, ok, err := s.RunNow(ctx, db, "busy"); !ok || err != nil {
					t.Error(ok, err)
				}
				if _, err := db.Exec(ctx, engines()[0].overdue); err != nil {
					t.Error(err)
				}
				if _, err := s.Tick(ctx, db); err != nil {
					t.Error(err)
				}
			}
		})
	}
	for range 4 {
		group.Go(func() {
			// Work until nothing is left, however late the first job comes.
			for ctx.Err() == nil {
				var done bool
				select {
				case <-queued:
					done = true
				default:
				}
				ok, err := poll(ctx)
				if err != nil {
					t.Error(err)
				}
				if ok {
					worked.Add(1)
				} else if done {
					return
				}
			}
		})
	}
	producers.Wait()
	close(queued)
	group.Wait()
	if n := worked.Load(); n < 2*each {
		t.Errorf("worked %d jobs of at least %d", n, 2*each)
	}
	var kept int
	check(t, record.ScanRow(ctx, db, "SELECT count(*) FROM grail_jobs.task_successes", nil, &kept))
	if kept == 0 || kept > 8 {
		t.Errorf("kept %d successes of one task", kept)
	}
}

func TestFind(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		ctx := t.Context()
		const mail Queue[string] = "mail"
		check(t, mail.Submit(ctx, db, "wait"))
		check(t, lanes.Submit(ctx, db, "fail"))
		poll, err := Runner[string]{Queue: lanes, Attempts: 1}.Handle(func(context.Context, int64, string) error { return errors.New("broken") }).Poll(db)
		check(t, err)
		_, _ = poll(ctx)
		failures, err := lanes.Failures(ctx, db, 0, 1)
		check(t, err)
		failed := failures[0]
		found, err := Find(ctx, db, 987654, failed.JobID, failed.JobID-1, failed.JobID)
		check(t, err)
		if len(found) != 2 || found[0].Queue != "mail" || found[0].Failure != nil || found[1].Queue != "lanes" || found[1].Failure == nil || *found[1].Failure != failed {
			t.Fatal(found, failed)
		}
		if n, retryErr := Queue[string](found[1].Queue).Retry(ctx, db, found[1].Failure.ID); n != 1 || retryErr != nil {
			t.Fatal(n, retryErr)
		}
		if found, err = Find(ctx, db); found != nil || err != nil {
			t.Fatal(found, err)
		}
	})
}
