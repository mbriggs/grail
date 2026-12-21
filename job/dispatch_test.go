//go:build !grail_sqlite

package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
)

func TestDispatchBounds(t *testing.T) {
	t.Parallel()
	q := Queue[any]("bad")
	for _, size := range []int{0, -1} {
		if _, err := q.DispatchNext(t.Context(), nil, size); err == nil {
			t.Fatal(size)
		}
		if _, err := q.ClearReadyInBatches(t.Context(), nil, size); err == nil {
			t.Fatal(size)
		}
	}
	if _, err := pollOne(t.Context(), nil, (Runner[int]{Queue: "bad", DispatchBatchSize: -1}).Handle(nil)); err == nil {
		t.Fatal("invalid batch size")
	}
}

func TestDispatchOneHotKey(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "exports"
	opt := Options{At: time.Now().Add(time.Hour), Concurrency: Concurrency{Key: "shared"}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAllWith(ctx, pg.WrapTx(tx), make([]int, 101), opt) }))
	a := q
	n, err := a.DispatchNext(ctx, pg.Wrap(db), 5)
	check(t, err)
	if n != 0 {
		t.Fatal("early", n)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	for i := range 3 {
		n, err = a.DispatchNext(ctx, pg.Wrap(db), 5)
		check(t, err)
		stats, statsErr := a.Stats(ctx, pg.Wrap(db))
		check(t, statsErr)
		admitted := int64(5 * (i + 1))
		if n != 5 || stats.Ready != 1 || stats.Blocked != admitted-1 || stats.Scheduled != 101-admitted {
			t.Fatal(n, stats)
		}
	}
	// Releasing one holder must not dispatch the rest of the scheduled page.
	nclear, err := a.ClearReadyInBatches(ctx, pg.Wrap(db), 1)
	check(t, err)
	stats, err := a.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if nclear != 1 || stats.Ready != 1 || stats.Blocked != 13 || stats.Scheduled != 86 {
		t.Fatal(nclear, stats)
	}
}

func TestDispatchOrderAndSkipLocked(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "events"
	now := time.Now().Add(time.Hour)
	var batch []Entry[int]
	for i, p := range []int32{0, 3, -1, -1, -100} {
		at := now
		if i == 0 {
			at = now.Add(-time.Minute)
		}
		if i == 4 {
			at = now.Add(time.Minute)
		}
		batch = append(batch, Entry[int]{Value: i, Options: Options{At: at, Priority: p, Concurrency: Concurrency{Key: fmt.Sprint(i)}}})
	}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueBatch(ctx, pg.WrapTx(tx), batch) }))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=available_at-interval '2 hours'")
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	observed, events := captureEvents(t)
	n, err := q.DispatchNext(observed, pg.Wrap(tx), 2)
	check(t, err)
	if n != 2 {
		t.Fatal(n)
	}
	ready := func(db queryRow) []int {
		var ids []int
		check(t, db.QueryRow(ctx, "SELECT array_agg(payload::int ORDER BY id) FROM grail_jobs.pending WHERE slot IS NOT NULL").Scan(&ids))
		return ids
	}
	if got := ready(tx); !slices.Equal(got, []int{0, 2}) {
		t.Fatal(got)
	}
	n, err = q.DispatchNext(observed, pg.Wrap(db), 2)
	check(t, err)
	if got := ready(db); n != 2 || !slices.Equal(got, []int{1, 3}) {
		t.Fatal(n, got)
	}
	check(t, tx.Rollback(ctx))
	n, err = q.DispatchNext(observed, pg.Wrap(db), 10)
	check(t, err)
	_, err = q.DispatchNext(observed, pg.Wrap(db), 10)
	check(t, err)
	checkKinds(t, *events, DispatchScheduled, DispatchScheduled, DispatchScheduled)
	for i, e := range *events {
		if e.Queue != "events" || e.Duration <= 0 || e.Err != nil || e.InTransaction != (i == 0) || e.Count != []int{2, 2, 10}[i] || e.Affected != []int64{2, 2, 3}[i] {
			t.Fatal(e)
		}
	}
	if got := ready(db); n != 3 || len(got) != 5 {
		t.Fatal(n, got)
	}
}

func TestDrainPastConflictPage(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"external", "transactional"} {
		t.Run(mode, func(t *testing.T) {
			db := testdb.Postgres(t, Migrations())
			ctx := t.Context()
			const q Queue[int] = "deliver"
			opt := Options{Concurrency: Concurrency{Group: "shared", Key: "busy", DiscardOnConflict: true}}
			check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				check(t, Queue[int]("paused").EnqueueWith(ctx, pg.WrapTx(tx), 1, opt))
				opt.At = time.Now().Add(time.Hour)
				check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{2, 3, 4, 5}, opt))
				opt.Concurrency.Key = "free"
				return q.EnqueueWith(ctx, pg.WrapTx(tx), 6, opt)
			}))
			_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE queue='deliver'")
			check(t, err)
			r := Runner[int]{Queue: q, DispatchBatchSize: 2}
			var seen []int
			handle := func(_ context.Context, _ int64, n int) error { seen = append(seen, n); return nil }
			poll := func(ctx context.Context) (bool, error) {
				if mode == "external" {
					return pollOne(ctx, db, r.Handle(handle))
				}
				return pollOne(ctx, db, r.HandleTx(func(ctx context.Context, _ pgx.Tx, id int64, n int) error { return handle(ctx, id, n) }))
			}
			observed, events := captureEvents(t)
			check(t, (Worker{Queues: []Poll{poll}}).Drain(observed))
			checkKinds(t, *events, Claim, Started, Completed, Polling, Polling)
			if e := (*events)[0]; e.Queue != "deliver" || e.InTransaction != (mode == "transactional") || e.Count != 1 || e.Execution != (*events)[1].Execution {
				t.Fatal(e)
			}
			if !slices.Equal(seen, []int{6}) {
				t.Fatal(seen)
			}
			stats, err := q.Stats(ctx, pg.Wrap(db))
			check(t, err)
			if stats != (jobadmin.Stats{}) {
				t.Fatal(stats)
			}
		})
	}
}

func TestBatchedClearPreservesPromotions(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "ready"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2, 3}, Options{Concurrency: Concurrency{Key: "one"}}))
		check(t, q.EnqueueAll(ctx, pg.WrapTx(tx), []int{4, 5, 6}))
		check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 7, Options{At: time.Now().Add(time.Hour)}))
		return Queue[int]("other").Enqueue(ctx, pg.WrapTx(tx), 8)
	}))
	n, err := q.ClearReadyInBatches(ctx, pg.Wrap(db), 1)
	check(t, err)
	var remaining []int
	check(t, db.QueryRow(ctx, "SELECT array_agg(payload::int ORDER BY id) FROM grail_jobs.pending").Scan(&remaining))
	if n != 4 || !slices.Equal(remaining, []int{2, 3, 7, 8}) {
		t.Fatal(n, remaining)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 || stats.Blocked != 1 || stats.Scheduled != 1 {
		t.Fatal(stats)
	}
}

func TestBatchedClearPartialFailure(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "clear"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, pg.WrapTx(tx), []int{1, 2, 3, 4}) }))
	_, err := db.Exec(ctx, `CREATE FUNCTION refuse_third() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'third'; END $$;
 CREATE TRIGGER refuse_third BEFORE DELETE ON grail_jobs.pending FOR EACH ROW
 WHEN (old.payload::int=3) EXECUTE FUNCTION refuse_third()`)
	check(t, err)
	n, err := q.ClearReadyInBatches(ctx, pg.Wrap(db), 2)
	checkKinds(t, *events, EnqueueAll, ClearReady)
	if (*events)[1].Affected != 2 || (*events)[1].Err == nil {
		t.Fatal(*events)
	}
	if n != 2 || err == nil {
		t.Fatal(n, err)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 2 {
		t.Fatal(stats)
	}
}

func TestDispatchMigration(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "upgrade"
	opt := Options{Concurrency: Concurrency{Key: "one"}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, opt))
		opt.At = time.Now().Add(time.Hour)
		return q.EnqueueWith(ctx, pg.WrapTx(tx), 3, opt)
	}))
	upgradeCycle(t, db, nil)
	n, err := q.ClearReadyInBatches(ctx, pg.Wrap(db), 1)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	var id int64
	check(t, db.QueryRow(ctx, "SELECT job_id FROM grail_jobs.claim('upgrade','token','1 minute')").Scan(&id))
	if id != 2 {
		t.Fatal(id)
	}
	upgradeCycle(t, db, nil)
	if _, err = take(ctx, db, string(q), 1); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Claimed != 1 || stats.Blocked != 1 {
		t.Fatal(stats)
	}
}

type failedDispatchDB struct {
	pg.DB
	failure error
}

func (db failedDispatchDB) Begin(context.Context) (pgx.Tx, error) { return nil, db.failure }

func TestDispatchShutdown(t *testing.T) {
	t.Parallel()
	cleanup := errors.New("dispatch cleanup")
	idle := fmt.Errorf("poll: %w", context.Canceled)
	for _, failure := range []error{
		idle,
		errors.Join(context.Canceled, cleanup),
		&pg.RollbackError{OpErr: context.Canceled, RollbackErr: cleanup},
		&pg.RollbackError{OpErr: cleanup, RollbackErr: context.Canceled},
	} {
		observed, events := captureEvents(t)
		ctx, cancel := context.WithCancel(observed)
		cancel()
		n, err := (Dispatcher{}).DispatchNext(ctx, pg.Wrap(failedDispatchDB{failure: failure}))
		if n != 0 || !errors.Is(err, failure) {
			t.Fatalf("dispatch returned %d, %v for %v", n, err, failure)
		}
		if errors.Is(failure, idle) {
			checkKinds(t, *events)
			continue
		}
		checkKinds(t, *events, DispatchScheduled)
		if event := (*events)[0]; event.Affected != 0 || !errors.Is(event.Err, failure) {
			t.Fatalf("lost dispatch failure %v in %+v", failure, event)
		}
	}
}

func TestDispatchObservationBoundary(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "dispatch-commit"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueWith(ctx, pg.WrapTx(tx), 1, Options{At: time.Now().Add(time.Hour), Concurrency: Concurrency{Key: "a"}})
	}))
	_, err := db.Exec(ctx, `UPDATE grail_jobs.pending SET available_at=now();
 CREATE FUNCTION reject_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'reject dispatch'; END $$;
 CREATE CONSTRAINT TRIGGER reject_dispatch AFTER UPDATE ON grail_jobs.pending
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.admission_id IS NULL AND NEW.admission_id IS NOT NULL)
 EXECUTE FUNCTION reject_dispatch()`)
	check(t, err)
	for name, run := range map[string]func(context.Context) (int, error){
		"global": func(ctx context.Context) (int, error) {
			return (Dispatcher{BatchSize: 2}).DispatchNext(ctx, pg.Wrap(db))
		},
		"queue": func(ctx context.Context) (int, error) { return q.DispatchNext(ctx, pg.Wrap(db), 2) },
	} {
		t.Run(name, func(t *testing.T) {
			observed, events := captureEvents(t)
			n, err := run(observed)
			checkKinds(t, *events, DispatchScheduled)
			event := (*events)[0]
			if n != 0 || err == nil || event.Err == nil || event.Affected != 0 || event.Count != 2 {
				t.Errorf("returned %d, %v and reported %+v", n, err, event)
			}
			*events = nil
			canceled, cancel := context.WithCancel(observed)
			cancel()
			n, err = run(canceled)
			if n != 0 || !errors.Is(err, context.Canceled) {
				t.Fatal(n, err)
			}
			checkKinds(t, *events)
		})
	}
	var pending int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE admission_id IS NULL").Scan(&pending))
	if pending != 1 {
		t.Fatal(pending)
	}
}
