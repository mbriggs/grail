package job

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestScheduledProducer(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	db := testdb.Postgres(t, Migrations())
	const q Queue[int] = "report"
	after := errors.New("reject after insert")
	var calls, commits []int
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	p := Producer[int]{Queue: q, AroundEnqueue: func(ctx context.Context, tx record.Tx, e *Entry[int], next Next) error {
		i := e.Value
		calls = append(calls, i)
		check(t, record.AfterCommit(tx, func() { commits = append(commits, i) }))
		_, err := tx.Exec(ctx, "INSERT INTO audit VALUES($1)", i)
		if err != nil || i == 1 {
			return err
		}
		e.Value *= 10
		e.Options.Priority--
		e.Options.At = at
		e.Options.Concurrency = Concurrency{Key: "override"}
		if err := next(ctx); err != nil {
			return err
		}
		if i == 2 {
			return after
		}
		return nil
	}}
	s := Scheduler{Producers: []ScheduledProducer{p.Scheduled()}, Dynamic: true, BatchSize: 1}
	for i, key := range []string{"veto", "fail", "ok", "dynamic"} {
		task, err := Recurring(key, "@daily", q, i+1, Options{Priority: 3})
		check(t, err)
		if i == 3 {
			check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return task.Schedule(ctx, pg.WrapTx(tx)) }))
		} else {
			s.Static = append(s.Static, task)
		}
	}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err := db.Exec(ctx, "CREATE TABLE audit(n integer);UPDATE grail_jobs.recurring_tasks SET next_at=now()")
	check(t, err)
	n, err := s.Tick(ctx, pg.Wrap(db))
	if !errors.Is(err, after) || n != 2 || !slices.Equal(calls, []int{4, 1, 2, 3}) || !slices.Equal(commits, []int{4, 3}) {
		t.Fatal(n, err, calls, commits)
	}
	checkKinds(t, *events, EnqueueRecurring, EnqueueRecurring, EnqueueRecurring, ThreadError, EnqueueRecurring)
	if !(*events)[1].Skipped || (*events)[2].JobID != 0 || !errors.Is((*events)[2].Err, after) {
		t.Fatal(*events)
	}
	var due, recorded, audit []int
	check(t, db.QueryRow(ctx, `SELECT array_agg(payload::int) FROM grail_jobs.recurring_tasks WHERE next_at<=now()`).Scan(&due))
	check(t, db.QueryRow(ctx, `SELECT array_agg(p.payload::int ORDER BY p.payload::int) FROM grail_jobs.pending p
 JOIN grail_jobs.recurring_executions r ON r.job_id=p.id
 WHERE priority=2 AND available_at=$1 AND concurrency_key=$2`, at, (Concurrency{Key: "override"}).digest("report")).Scan(&recorded))
	check(t, db.QueryRow(ctx, "SELECT array_agg(n ORDER BY n) FROM audit").Scan(&audit))
	if !slices.Equal(due, []int{2}) || !slices.Equal(recorded, []int{30, 40}) || !slices.Equal(audit, []int{3, 4}) {
		t.Fatal(due, recorded, audit)
	}
	_, err = db.Exec(ctx, `UPDATE grail_jobs.recurring_tasks t SET next_at=r.run_at FROM grail_jobs.recurring_executions r WHERE t.task_key=r.task_key`)
	check(t, err)
	calls = nil
	n, err = s.Tick(ctx, pg.Wrap(db))
	if !errors.Is(err, after) || n != 0 || !slices.Equal(calls, []int{2}) {
		t.Fatal(n, err, calls)
	}
}

func TestScheduledProducerConcurrency(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var calls atomic.Int64
	p := Producer[int]{Queue: "work", AroundEnqueue: func(ctx context.Context, _ record.Tx, _ *Entry[int], next Next) error {
		calls.Add(1)
		return next(ctx)
	}}
	s := Scheduler{Producers: []ScheduledProducer{p.Scheduled()}, Concurrency: 3, BatchSize: 7}
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 SELECT n::text,false,'@daily',now(),'work',to_jsonb(n),0,false FROM generate_series(1,51)n`)
	check(t, err)
	var wg sync.WaitGroup
	var counts [3]int
	var errs [3]error
	for i := range counts {
		wg.Go(func() { counts[i], errs[i] = s.Tick(ctx, pg.Wrap(db)) })
	}
	wg.Wait()
	check(t, errors.Join(errs[:]...))
	if calls.Load() != 51 || counts[0]+counts[1]+counts[2] != 51 {
		t.Fatal(calls.Load(), counts)
	}
}

func TestScheduledProducerValidation(t *testing.T) {
	t.Parallel()
	p := Producer[int]{Queue: "mail"}.Scheduled()
	for _, list := range [][]ScheduledProducer{{{}}, {p, p}, {Producer[int]{Queue: " "}.Scheduled()}} {
		s := Scheduler{Producers: list}
		if _, err := s.Tick(t.Context(), nil); err == nil {
			t.Fatal(list)
		}
	}
}

func TestScheduledProducerCommit(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 SELECT k,false,'@daily',now(),'reports','{}',0,false FROM unnest(ARRAY['before','after','deferred','ok']) k;
 CREATE FUNCTION fail_enqueue() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'reject commit'; END $$;
 CREATE CONSTRAINT TRIGGER reject_enqueue AFTER INSERT ON grail_jobs.pending
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.priority=1) EXECUTE FUNCTION fail_enqueue()`)
	check(t, err)
	p := Producer[struct{}]{Queue: "reports", AroundEnqueue: func(ctx context.Context, tx record.Tx, e *Entry[struct{}], next Next) error {
		o, ok := CurrentOccurrence(ctx)
		if !ok || o.Queue != "reports" || o.ScheduledAt.IsZero() {
			t.Fatal(o)
		}
		switch o.TaskKey {
		case "before":
			panic("before")
		case "after":
			check(t, record.AfterCommit(tx, func() { panic("after") }))
		case "deferred":
			e.Options.Priority = 1
		}
		return next(ctx)
	}}
	s := Scheduler{Producers: []ScheduledProducer{p.Scheduled()}}
	n, err := s.Tick(ctx, pg.Wrap(db))
	if n != 2 || err == nil {
		t.Fatal(n, err)
	}
	checkKinds(t, *events, EnqueueRecurring, ThreadError, EnqueueRecurring, ThreadError, EnqueueRecurring, ThreadError, EnqueueRecurring)
	for _, e := range *events {
		committed := e.TaskKey == "after" || e.TaskKey == "ok"
		if e.Skipped || (e.JobID != 0) != committed || (e.Err == nil) != (e.TaskKey == "ok") {
			t.Fatal(e)
		}
	}
	var due, done []string
	check(t, db.QueryRow(ctx, "SELECT array_agg(task_key ORDER BY task_key) FROM grail_jobs.recurring_tasks WHERE next_at<=now()").Scan(&due))
	check(t, db.QueryRow(ctx, "SELECT array_agg(task_key ORDER BY task_key) FROM grail_jobs.recurring_executions").Scan(&done))
	if !slices.Equal(due, []string{"before", "deferred"}) || !slices.Equal(done, []string{"after", "ok"}) {
		t.Fatal(due, done)
	}
}

func TestScheduledProducerSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	const q Queue[struct{}] = "reports"
	opts := Options{Concurrency: Concurrency{Key: "one", DiscardOnConflict: true}}
	task, err := Recurring("limited", "@daily", q, struct{}{}, opts)
	check(t, err)
	p := Producer[struct{}]{Queue: q, AroundEnqueue: func(ctx context.Context, _ record.Tx, e *Entry[struct{}], next Next) error {
		e.Options.Priority = 7
		return next(ctx)
	}}
	s := Scheduler{Static: []Task{task}, Producers: []ScheduledProducer{p.Scheduled()}}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, `UPDATE grail_jobs.recurring_tasks SET next_at=now()-interval '2 days',payload='{"new":42}'`)
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	n, err := s.Tick(ctx, pg.WrapTx(tx))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	check(t, tx.Rollback(ctx))
	for _, want := range []int{1, 0} {
		n, err = s.Tick(ctx, pg.Wrap(db))
		check(t, err)
		if n != want {
			t.Fatal(n, want)
		}
	}
	var count int
	check(t, db.QueryRow(ctx, `SELECT count(*) FROM grail_jobs.pending WHERE priority=7 AND payload='{"new":42}'
 AND concurrency_key=$1`, opts.Concurrency.digest("reports")).Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.recurring_executions").Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
}

func TestScheduledProducerStalePage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 SELECT n::text,false,'@daily',now(),'work',to_jsonb(n),0,false FROM generate_series(1,5)n`)
	check(t, err)
	var calls []int
	p := Producer[int]{Queue: "work", AroundEnqueue: func(ctx context.Context, tx record.Tx, e *Entry[int], next Next) error {
		calls = append(calls, e.Value)
		if e.Value == 1 {
			_, execErr := tx.Exec(ctx, `UPDATE grail_jobs.recurring_tasks SET schedule='@hourly' WHERE task_key='2';
 UPDATE grail_jobs.recurring_tasks SET queue='changed' WHERE task_key='3';
 UPDATE grail_jobs.recurring_tasks SET payload='"invalid"' WHERE task_key='4';
 UPDATE grail_jobs.recurring_tasks SET payload='55',priority=15 WHERE task_key='5'`)
			if execErr != nil {
				return execErr
			}
		}
		if e.Value == 55 && e.Options.Priority != 15 {
			t.Fatal(e)
		}
		return next(ctx)
	}}
	s := Scheduler{Producers: []ScheduledProducer{p.Scheduled()}}
	n, err := s.Tick(ctx, pg.Wrap(db))
	if !errors.Is(err, ErrInvalidPayload) || n != 2 || !slices.Equal(calls, []int{1, 55}) {
		t.Fatal(n, err, calls)
	}
	var due []string
	check(t, db.QueryRow(ctx, "SELECT array_agg(task_key ORDER BY task_key) FROM grail_jobs.recurring_tasks WHERE next_at<=now()").Scan(&due))
	if !slices.Equal(due, []string{"2", "3", "4"}) {
		t.Fatal(due)
	}
}
