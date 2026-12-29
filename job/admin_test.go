package job

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
)

func TestPausePriorityAndLatency(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	q := Queue[string]("reports")
	admin := q
	for range 2 {
		check(t, admin.Pause(ctx, pg.Wrap(db)))
	}
	names, err := jobadmin.Queues(ctx, pg.Wrap(db))
	check(t, err)
	if !slices.Equal(names, []string{string(admin)}) {
		t.Fatal(names)
	}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), "normal", Options{At: time.Now().Add(-time.Minute)}))
		check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []string{"later"}, Options{At: time.Now().Add(time.Hour), Priority: -100}))
		check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []string{"first", "second"}, Options{Priority: -10}))
		check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), "last", Options{At: time.Now().Add(-2 * time.Minute), Priority: 1}))
		return Queue[string]("other").Enqueue(ctx, pg.WrapTx(tx), "unpaused")
	}))
	stats, err := admin.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if !stats.Paused || stats.Ready != 4 || stats.Scheduled != 1 || stats.Latency < 119*time.Second || stats.Latency > 130*time.Second {
		t.Fatal(stats)
	}
	if _, takeErr := take(ctx, pg.Wrap(db), string(q), 0); !errors.Is(takeErr, sql.ErrNoRows) {
		t.Fatal(takeErr)
	}
	other, err := take(ctx, pg.Wrap(db), "other", 0)
	check(t, err)
	check(t, other.apply(ctx, pg.Wrap(db), resolution{}))
	for range 2 {
		check(t, admin.Resume(ctx, pg.Wrap(db)))
	}
	var order []string
	for range 5 {
		_, performOneErr := pollOne(ctx, db, q.Handle(func(_ context.Context, _ int64, v string) error { order = append(order, v); return nil }))
		check(t, performOneErr)
	}
	if !slices.Equal(order, []string{"first", "second", "normal", "last"}) {
		t.Fatal(order)
	}
	stats, err = admin.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats != (Stats{Scheduled: 1}) {
		t.Fatal(stats)
	}
}

func TestClearReady(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	q := Queue[int]("cleanup")
	a := q
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueAll(ctx, pg.WrapTx(tx), []int{1, 2, 3, 4}))
		check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 5, Options{At: time.Now().Add(time.Hour)}))
		return Queue[int]("other").Enqueue(ctx, pg.WrapTx(tx), 6)
	}))
	failed, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	check(t, failed.apply(ctx, pg.Wrap(db), resolution{action: park, cause: ErrInvalidPayload}))
	live, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	expired, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE id=$1", expired.id)
	check(t, err)
	check(t, a.Pause(ctx, pg.Wrap(db)))
	n, err := a.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	stats, err := a.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Latency <= 0 || stats.Latency > time.Minute { // The expired job needs a worker.
		t.Error(stats.Latency)
	}
	stats.Latency = 0
	if stats != (Stats{Paused: true, Claimed: 1, Expired: 1, Failed: 1, Scheduled: 1}) {
		t.Fatal(stats)
	}
	check(t, live.apply(ctx, pg.Wrap(db), resolution{}))
	other, err := Queue[any]("other").Stats(ctx, pg.Wrap(db))
	check(t, err)
	if other.Ready != 1 {
		t.Fatal(other)
	}
}

func TestFailureAdministration(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	q := Queue[string]("bad")
	a := q
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,priority) SELECT 'bad','{}',-3 FROM generate_series(1,3)`)
	check(t, err)
	fail := func() {
		worked, performOneErr := pollOne(ctx, db, q.Handle(func(context.Context, int64, string) error { t.Fatal("malformed payload dispatched"); return nil }))
		if !worked || !errors.Is(performOneErr, ErrInvalidPayload) {
			t.Fatal(worked, performOneErr)
		}
	}
	for range 3 {
		fail()
	}
	first, err := a.Failures(ctx, pg.Wrap(db), 0, 2)
	check(t, err)
	if len(first) != 2 || first[0].Cursor() >= first[1].Cursor() || first[0].LastError == "" || first[0].Attempts != 1 || first[0].FailedAt.IsZero() || first[0].Priority != -3 {
		t.Fatal(first)
	}
	rest, err := a.Failures(ctx, pg.Wrap(db), first[1].Cursor(), 2)
	check(t, err)
	if len(rest) != 1 || rest[0].Cursor() <= first[1].Cursor() {
		t.Fatal(rest)
	}
	ids := []FailureID{first[1].ID, first[0].ID, first[1].ID}
	n, err := Queue[any]("other").Discard(ctx, pg.Wrap(db), ids...)
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	observed, events := captureEvents(t)
	n, err = a.Discard(observed, pg.WrapTx(tx), ids...)
	checkKinds(t, *events, DiscardFailures)
	e := (*events)[0]
	if e.Count != 3 || e.Affected != 2 || !e.InTransaction || e.Err != nil {
		t.Fatal(e)
	}
	check(t, err)
	if n != 2 {
		t.Fatal(n)
	}
	check(t, tx.Rollback(ctx))
	n, err = a.Retry(ctx, pg.Wrap(db), ids...)
	check(t, err)
	if n != 2 {
		t.Fatal(n)
	}
	var reset int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE failure_id IS NULL AND attempts=0 AND last_error IS NULL AND priority=-3").Scan(&reset))
	if reset != 2 {
		t.Fatal(reset)
	}
	fail()
	fail()
	n, err = a.Discard(ctx, pg.Wrap(db), ids...)
	check(t, err)
	if n != 0 {
		t.Fatal("stale failure discarded a later attempt")
	}
	again, err := a.Failures(ctx, pg.Wrap(db), rest[0].Cursor(), 2)
	check(t, err)
	if len(again) != 2 || again[0].JobID != first[0].JobID || again[1].JobID != first[1].JobID {
		t.Fatal(again)
	}
	n, err = a.Discard(ctx, pg.Wrap(db), again[0].ID, again[1].ID, rest[0].ID)
	check(t, err)
	if n != 3 {
		t.Fatal(n)
	}
}

func TestConcurrentFailureActions(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := Queue[any]("concurrent")
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,failed_at) SELECT 'concurrent','{}',now() FROM generate_series(1,50)`)
	check(t, err)
	failures, err := a.Failures(ctx, pg.Wrap(db), 0, 50)
	check(t, err)
	var ids []FailureID
	for _, f := range failures {
		ids = append(ids, f.ID)
	}
	reverse := slices.Clone(ids)
	slices.Reverse(reverse)
	type result struct {
		err error
		n   int64
	}
	done := make(chan result, 2)
	go func() { n, err := a.Discard(ctx, pg.Wrap(db), reverse...); done <- result{n: n, err: err} }()
	go func() { n, err := a.Retry(ctx, pg.Wrap(db), ids...); done <- result{n: n, err: err} }()
	x, y := <-done, <-done
	check(t, x.err)
	check(t, y.err)
	if x.n+y.n != 50 || x.n*y.n != 0 {
		t.Fatal(x, y)
	}
}

func TestUpgradeFailureAdministration(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,failed_at,last_error,attempts)
 VALUES('legacy','null',now(),'legacy error',5)`)
	check(t, err)
	upgradeCycle(t, db, nil)
	a := Queue[any]("legacy")
	failures, err := a.Failures(ctx, pg.Wrap(db), 0, 1)
	check(t, err)
	if len(failures) != 1 || failures[0].LastError != "legacy error" || failures[0].ID.ID < 1 {
		t.Fatal(failures)
	}
	refuseUninstall(t, db)
	_, err = a.Retry(ctx, pg.Wrap(db), failures[0].ID)
	check(t, err)
	check(t, a.Pause(ctx, pg.Wrap(db)))
	refuseUninstall(t, db)
	check(t, a.Resume(ctx, pg.Wrap(db)))
	upgradeCycle(t, db, nil)
	stats, err := a.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 {
		t.Fatal(stats)
	}
}

func TestLatencyBounds(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[any] = "archive"
	for _, stamp := range []string{"1600-01-01 UTC", "-infinity"} {
		t.Run(stamp, func(t *testing.T) {
			_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,available_at)
 VALUES ('archive','{}',$1::text::timestamptz)`, stamp)
			check(t, err)
			stats, err := q.Stats(ctx, pg.Wrap(db))
			check(t, err)
			if stats.Ready != 1 || stats.Latency != time.Duration(1<<63-1) || !strings.HasPrefix(stats.HumanLatency(), "at least 292 years") {
				t.Error(stats)
			}
			_, err = q.clearReady(ctx, pg.Wrap(db))
			check(t, err)
		})
	}
}

// Replay the two bulk actions from testdata/process_loss.rb after failure.
// Grail addresses a particular failure generation, Solid Queue the job.
func TestFailureLockHandoff(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const admin Queue[any] = "delivery"
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,attempts,failed_at)
 SELECT 'delivery','{}',3,now() FROM generate_series(1,64)`)
	check(t, err)
	failures, err := admin.Failures(ctx, pg.Wrap(db), 0, 64)
	check(t, err)
	if len(failures) != 64 {
		t.Fatal(len(failures))
	}
	var ready []int64
	for i := range 16 {
		batch := failures[4*i : 4*i+4]
		ids := make([]FailureID, len(batch))
		for j, f := range batch {
			ids[j] = f.ID
		}
		commit := i%4 < 2
		retryFirst := i%2 == 0
		failureLockHandoff(t, ctx, db, admin, ids, retryFirst, commit)
		if retryFirst == commit {
			for _, f := range batch {
				ready = append(ready, f.JobID)
			}
		}
	}
	rows, err := db.Query(ctx, "SELECT id FROM grail_jobs.pending ORDER BY id")
	check(t, err)
	got, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	check(t, err)
	stats, err := admin.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if !slices.Equal(got, ready) || stats.Ready != 32 {
		t.Fatal(got, stats)
	}
	var dirty bool
	check(t, db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM grail_jobs.pending WHERE attempts<>0 OR failure_id IS NOT NULL)").Scan(&dirty))
	if dirty {
		t.Fatal("retry kept a previous failure or attempt count")
	}
}

func failureLockHandoff(t *testing.T, ctx context.Context, db *pgxpool.Pool, admin Queue[any], ids []FailureID, retryFirst, commit bool) {
	t.Helper()
	first, second := admin.Retry, admin.Discard
	if !retryFirst {
		first, second = second, first
	}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.RollbackContext(ctx, t, tx)
	n, err := first(ctx, pg.WrapTx(tx), ids...)
	check(t, err)
	if n != int64(len(ids)) {
		t.Fatalf("first changed %d rows", n)
	}
	conn, err := db.Acquire(ctx)
	check(t, err)
	pid := conn.Conn().PgConn().PID()
	slices.Reverse(ids)
	type result struct {
		err error
		n   int64
	}
	done := make(chan result, 1)
	go func() {
		defer conn.Release()
		n, err := second(ctx, pg.Wrap(conn), ids...)
		done <- result{n: n, err: err}
	}()
	testdb.WaitForBlock(t, ctx, tx, pid, done)
	var want int64
	if commit {
		check(t, tx.Commit(ctx))
	} else {
		check(t, tx.Rollback(ctx))
		want = int64(len(ids))
	}
	r := <-done
	check(t, r.err)
	if r.n != want {
		t.Fatalf("second changed %d rows, want %d", r.n, want)
	}
}
