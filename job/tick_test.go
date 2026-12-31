package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
)

type scheduleQueries struct {
	pg.DB
	pages  []int
	writes int
}

func (d *scheduleQueries) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "LIMIT") {
		d.pages = append(d.pages, args[len(args)-1].(int))
	}
	return d.DB.Query(ctx, sql, args...)
}

// Observed enqueues use a transaction. Keep counting the actual statements
// after Begin, including duplicate writes within the same transaction.
func (d *scheduleQueries) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := d.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return scheduleTx{Tx: tx, queries: d}, nil
}

type scheduleTx struct {
	pgx.Tx
	queries *scheduleQueries
}

func (tx scheduleTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "grail_jobs.enqueue_recurring") {
		tx.queries.writes++
	}
	return tx.Tx.Query(ctx, sql, args...)
}

func TestSchedulerPages(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	s := Scheduler{CatchUp: true, BatchSize: 7, Dynamic: true}
	for i := range 22 {
		task, err := Recurring(fmt.Sprintf("task-%02d", i), "@every 1s", Queue[int]("reports"), i, Options{})
		check(t, err)
		s.Static = append(s.Static, task)
	}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at='2025-01-01 00:00:00+00'")
	check(t, err)
	counted := &scheduleQueries{DB: db}
	var keys []string
	observed := WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind != EnqueueRecurring {
			return
		}
		keys = append(keys, e.TaskKey)
		if len(keys) == 1 {
			// A task created during a tick waits for the next pass, even if due.
			_, execErr := db.Exec(ctx, `INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 VALUES('late',true,'@daily','2025-01-01 00:00:00+00','reports','0',0,false)`)
			check(t, execErr)
		}
	})
	n, err := s.Tick(observed, pg.Wrap(counted))
	check(t, err)
	if n != 22 || counted.writes != 22 || !slices.Equal(counted.pages, []int{7, 7, 7, 7}) || len(keys) != 22 {
		t.Fatal(n, counted, keys)
	}
	for i, key := range keys {
		if key != s.Static[i].key {
			t.Fatal(keys)
		}
	}
	var advanced int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.recurring_tasks WHERE next_at='2025-01-01 00:00:01+00'").Scan(&advanced))
	if advanced != 22 {
		t.Fatal(advanced)
	}
	if n, err := s.Tick(ctx, pg.Wrap(db)); err != nil || n != 23 {
		t.Fatal(n, err)
	}
}

func TestSchedulerSyncPagesAtomic(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	a, err := Recurring("a", "@daily", Queue[int]("first"), 1, Options{})
	check(t, err)
	b, err := Recurring("b", "@daily", Queue[int]("dynamic"), 2, Options{})
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return b.Schedule(ctx, pg.WrapTx(tx)) }))
	if err = (Scheduler{CatchUp: true, Static: []Task{a, b}, BatchSize: 1}).Sync(ctx, pg.Wrap(db)); err == nil {
		t.Fatal("dynamic conflict")
	}
	tasks, err := jobadmin.RecurringTasks(ctx, pg.Wrap(db))
	check(t, err)
	if len(tasks) != 1 || tasks[0].Key != "b" || !tasks[0].Dynamic {
		t.Fatal(tasks)
	}
}

func TestSchedulerCommitError(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 VALUES('bad',false,'@daily',now(),'invalid','0',0,false),('ok',false,'@daily',now(),'reports','0',0,false);
 CREATE FUNCTION fail_enqueue() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'reject commit'; END $$;
 CREATE CONSTRAINT TRIGGER reject_enqueue AFTER INSERT ON grail_jobs.pending
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.queue='invalid') EXECUTE FUNCTION fail_enqueue()`)
	check(t, err)
	n, err := (Scheduler{CatchUp: true, BatchSize: 1}).Tick(ctx, pg.Wrap(db))
	if n != 1 || err == nil {
		t.Fatal(n, err)
	}
	checkKinds(t, *events, EnqueueRecurring, ThreadError, EnqueueRecurring)
	bad, ok := (*events)[0], (*events)[2]
	if bad.Err == nil || bad.JobID != 0 || bad.Skipped || ok.JobID == 0 || ok.Err != nil {
		t.Fatal(*events)
	}
	var due, done string
	check(t, db.QueryRow(ctx, "SELECT task_key FROM grail_jobs.recurring_tasks WHERE next_at<=now()").Scan(&due))
	check(t, db.QueryRow(ctx, "SELECT task_key FROM grail_jobs.recurring_executions").Scan(&done))
	if due != "bad" || done != "ok" {
		t.Fatal(due, done)
	}
}

func TestConcurrentSchedulers(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := Scheduler{CatchUp: true, BatchSize: 11, Concurrency: 3}
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 SELECT n::text,false,'@daily',now(),'reports',to_jsonb(n),0,false FROM generate_series(1,101)n`)
	check(t, err)
	var group sync.WaitGroup
	var counts [3]int
	var errs [3]error
	for i := range counts {
		group.Go(func() { counts[i], errs[i] = s.Tick(ctx, pg.Wrap(db)) })
	}
	group.Wait()
	check(t, errors.Join(errs[:]...))
	var pending, unique, markers int
	check(t, db.QueryRow(ctx, `SELECT count(*),count(distinct payload),(SELECT count(*) FROM grail_jobs.recurring_executions) FROM grail_jobs.pending`).Scan(&pending, &unique, &markers))
	if counts[0]+counts[1]+counts[2] != 101 || pending != 101 || unique != 101 || markers != 101 {
		t.Fatal(counts, pending, unique, markers)
	}
}

func TestSchedulerValidation(t *testing.T) {
	t.Parallel()
	for _, s := range []Scheduler{{Interval: -1}, {BatchSize: -1}, {Concurrency: -1}, {Concurrency: 2}} {
		if _, err := s.Tick(t.Context(), nil); err == nil {
			t.Fatal(s)
		}
		if err := s.Run(t.Context(), nil); err == nil {
			t.Fatal(s)
		}
	}
}

func TestSchedulerIndependentEnqueues(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	key := Concurrency{Key: "slow"}
	slow, err := Recurring("slow", "@daily", Queue[int]("mail"), 1, Options{Concurrency: key})
	check(t, err)
	fast, err := Recurring("fast", "@daily", Queue[int]("mail"), 2, Options{})
	check(t, err)
	s := Scheduler{CatchUp: true, Static: []Task{slow, fast}, Concurrency: 2}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now()")
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	check(t, Queue[int]("mail").EnqueueWith(ctx, pg.WrapTx(tx), 0, Options{Concurrency: key}))
	if _, err := s.Tick(ctx, pg.WrapTx(tx)); err == nil {
		t.Fatal("shared a transaction across goroutines")
	}
	started := make(chan Event, 2)
	done := make(chan error, 1)
	observed := WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind == EnqueueRecurring {
			started <- e
		}
	})
	go func() {
		n, err := s.Tick(observed, pg.Wrap(db))
		if err == nil && n != 2 {
			err = fmt.Errorf("enqueued %d jobs", n)
		}
		done <- err
	}()
	select {
	case e := <-started:
		if e.TaskKey != "fast" || e.Err != nil || e.JobID == 0 {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check(t, tx.Rollback(ctx))
	check(t, <-done)
	if e := <-started; e.TaskKey != "slow" || e.JobID == 0 {
		t.Fatal(e)
	}
}

func TestSchedulerStalePage(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 SELECT n::text,false,'@daily',now(),'original','0',0,false FROM generate_series(1,4)n`)
	check(t, err)
	var got []Event
	observed := WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind != EnqueueRecurring {
			return
		}
		got = append(got, e)
		if len(got) == 1 {
			_, execErr := db.Exec(ctx, `UPDATE grail_jobs.recurring_tasks SET queue='changed' WHERE task_key='2';
 UPDATE grail_jobs.recurring_tasks SET schedule='@hourly' WHERE task_key='3';
 UPDATE grail_jobs.recurring_tasks SET payload='4' WHERE task_key='4'`)
			check(t, execErr)
		}
	})
	n, err := (Scheduler{CatchUp: true}).Tick(observed, pg.Wrap(db))
	check(t, err)
	if n != 2 || len(got) != 4 || !got[1].Skipped || !got[2].Skipped || got[3].Skipped {
		t.Fatal(n, got)
	}
	var payload int
	check(t, db.QueryRow(ctx, "SELECT payload::int FROM grail_jobs.pending ORDER BY id DESC LIMIT 1").Scan(&payload))
	if payload != 4 {
		t.Fatal("stale payload", payload)
	}
	if n, err := (Scheduler{CatchUp: true}).Tick(ctx, pg.Wrap(db)); n != 2 || err != nil {
		t.Fatal(n, err)
	}
}

func TestSchedulerSavepoint(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 SELECT n::text,false,'@daily',now(),'reports',to_jsonb(n),0,false FROM generate_series(1,3)n;
 ALTER TABLE grail_jobs.pending ADD CONSTRAINT reject_two CHECK (payload<>'2'::jsonb)`)
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	n, err := (Scheduler{CatchUp: true, BatchSize: 1}).Tick(ctx, pg.WrapTx(tx))
	checkKinds(t, *events, EnqueueRecurring, EnqueueRecurring, ThreadError, EnqueueRecurring)
	if err == nil || n != 2 || (*events)[2].TaskKey != "2" || !errors.Is(err, (*events)[2].Err) {
		t.Fatal(n, err, *events)
	}
	for _, e := range *events {
		if !e.InTransaction {
			t.Fatal(e)
		}
	}
	var count int
	check(t, tx.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.recurring_executions").Scan(&count))
	if count != 2 {
		t.Fatal(count)
	}
	check(t, tx.Rollback(ctx))
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending").Scan(&count))
	if count != 0 {
		t.Fatal(count)
	}
}

func TestSchedulerCancelBetweenTasks(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 SELECT n::text,false,'@daily',now(),'reports',to_jsonb(n),0,false FROM generate_series(1,5)n`)
	check(t, err)
	observed := WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind == EnqueueRecurring {
			cancel()
		}
	})
	s := Scheduler{CatchUp: true, BatchSize: 2}
	if n, err := s.Tick(observed, pg.Wrap(db)); n != 1 || !errors.Is(err, context.Canceled) {
		t.Fatal(n, err)
	}
	if n, err := s.Tick(t.Context(), pg.Wrap(db)); n != 4 || err != nil {
		t.Fatal(n, err)
	}
}

// Repeated full pages can switch a prepared continuation to a generic plan.
// When only the final task is due, the ID index must not walk the intervening
// future tasks. Measure actual table visits on the same transaction as Tick.
func TestSchedulerSparsePages(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, `
 SET LOCAL plan_cache_mode=force_generic_plan;
 SET LOCAL TIME ZONE 'Asia/Kathmandu';
 SET LOCAL DateStyle='SQL, DMY';
 INSERT INTO grail_jobs.recurring_tasks(task_key,dynamic,schedule,next_at,queue,payload,priority,discard_on_conflict)
 SELECT 'r'||n,false,'@daily',now()+interval '1 day','mail','0',0,false
 FROM generate_series(1,20000) n;
 UPDATE grail_jobs.recurring_tasks SET next_at=now() WHERE id<=9 OR id=20000;
 ANALYZE grail_jobs.recurring_tasks;`)
	check(t, err)
	visits := func() int64 {
		var n int64
		check(t, tx.QueryRow(ctx, `SELECT seq_tup_read+idx_tup_fetch FROM pg_stat_xact_user_tables
 WHERE relid='grail_jobs.recurring_tasks'::regclass`).Scan(&n))
		return n
	}
	before := visits()
	n, err := (Scheduler{CatchUp: true, BatchSize: 1}).Tick(ctx, pg.WrapTx(tx))
	check(t, err)
	if n != 10 {
		t.Fatal(n)
	}
	read := visits() - before
	t.Logf("task rows visited: %d", read)
	if read == 0 || read > 200 {
		t.Fatalf("visited %d task rows for ten enqueues", read)
	}

	page := func(cutoff time.Time, after, end int64) []int64 {
		t.Helper()
		rows, queryErr := tx.Query(ctx, nextTaskPage, cutoff, false, after, end, 2)
		check(t, queryErr)
		ids, queryErr := pgx.CollectRows(rows, func(row pgx.CollectableRow) (int64, error) {
			var id int64
			scanErr := row.Scan(&id, nil, nil, nil, nil, nil)
			return id, scanErr
		})
		check(t, queryErr)
		return ids
	}
	// Simulate an earlier statement seeing a later clock. Include the
	// cutoff itself and exclude rows past either frozen boundary.
	var cutoff time.Time
	check(t, tx.QueryRow(ctx, "SELECT next_at FROM grail_jobs.recurring_tasks WHERE id=10").Scan(&cutoff))
	_, err = tx.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=next_at+interval '1 second' WHERE id=11")
	check(t, err)
	if ids := page(cutoff, 9, 11); !slices.Equal(ids, []int64{10}) {
		t.Fatal(ids)
	}
	// An always-sorted scan over due times would visit the whole backlog
	// again on every page when most tasks are overdue.
	_, err = tx.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now(); ANALYZE grail_jobs.recurring_tasks")
	check(t, err)
	check(t, tx.QueryRow(ctx, "SELECT now()").Scan(&cutoff))
	before = visits()
	if ids := page(cutoff, 9, 20000); !slices.Equal(ids, []int64{10, 11}) {
		t.Fatal(ids)
	}
	if read := visits() - before; read == 0 || read > 200 {
		t.Fatalf("visited %d task rows for a dense page of two", read)
	}
}
