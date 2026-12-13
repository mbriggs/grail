package job

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
	"grail/migrate"
)

func TestPausePriorityAndLatency(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	q := Queue[string]("reports")
	admin := q.Admin()
	for range 2 {
		check(t, admin.Pause(ctx, db))
	}
	names, err := Queues(ctx, db)
	check(t, err)
	if !slices.Equal(names, []Admin{admin}) {
		t.Fatal(names)
	}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueWith(ctx, tx, "normal", Options{At: time.Now().Add(-time.Minute)}))
		check(t, q.EnqueueAllWith(ctx, tx, []string{"later"}, Options{At: time.Now().Add(time.Hour), Priority: -100}))
		check(t, q.EnqueueAllWith(ctx, tx, []string{"first", "second"}, Options{Priority: -10}))
		check(t, q.EnqueueWith(ctx, tx, "last", Options{At: time.Now().Add(-2 * time.Minute), Priority: 1}))
		return Queue[string]("other").Enqueue(ctx, tx, "unpaused")
	}))
	stats, err := admin.Stats(ctx, db)
	check(t, err)
	if !stats.Paused || stats.Ready != 4 || stats.Scheduled != 1 || stats.Latency < 119*time.Second || stats.Latency > 130*time.Second {
		t.Fatal(stats)
	}
	if _, err := take(ctx, db, string(q), 0); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	other, err := take(ctx, db, "other", 0)
	check(t, err)
	check(t, other.apply(ctx, db, resolution{}))
	for range 2 {
		check(t, admin.Resume(ctx, db))
	}
	var order []string
	for range 5 {
		_, err := q.PerformOne(ctx, db, func(_ context.Context, _ int64, v string) error { order = append(order, v); return nil })
		check(t, err)
	}
	if !slices.Equal(order, []string{"first", "second", "normal", "last"}) {
		t.Fatal(order)
	}
	stats, err = admin.Stats(ctx, db)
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
	a := q.Admin()
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueAll(ctx, tx, []int{1, 2, 3, 4}))
		check(t, q.EnqueueAt(ctx, tx, 5, time.Now().Add(time.Hour)))
		return Queue[int]("other").Enqueue(ctx, tx, 6)
	}))
	failed, err := take(ctx, db, string(q), 0)
	check(t, err)
	check(t, failed.apply(ctx, db, resolution{action: park, cause: ErrInvalidPayload}))
	live, err := take(ctx, db, string(q), 0)
	check(t, err)
	expired, err := take(ctx, db, string(q), 0)
	check(t, err)
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE id=$1", expired.id)
	check(t, err)
	check(t, a.Pause(ctx, db))
	n, err := a.ClearReady(ctx, db)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	stats, err := a.Stats(ctx, db)
	check(t, err)
	if stats != (Stats{Paused: true, Claimed: 1, Expired: 1, Failed: 1, Scheduled: 1}) {
		t.Fatal(stats)
	}
	check(t, live.apply(ctx, db, resolution{}))
	other, err := Admin("other").Stats(ctx, db)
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
	a := q.Admin()
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,priority) SELECT 'bad','{}',-3 FROM generate_series(1,3)`)
	check(t, err)
	fail := func() {
		worked, err := q.PerformOne(ctx, db, func(context.Context, int64, string) error { t.Fatal("malformed payload dispatched"); return nil })
		if !worked || !errors.Is(err, ErrInvalidPayload) {
			t.Fatal(worked, err)
		}
	}
	for range 3 {
		fail()
	}
	first, err := a.Failures(ctx, db, 0, 2)
	check(t, err)
	if len(first) != 2 || first[0].ID >= first[1].ID || first[0].LastError == "" || first[0].Attempts != 1 || first[0].FailedAt.IsZero() || first[0].Priority != -3 {
		t.Fatal(first)
	}
	rest, err := a.Failures(ctx, db, first[1].ID, 2)
	check(t, err)
	if len(rest) != 1 || rest[0].ID <= first[1].ID {
		t.Fatal(rest)
	}
	ids := []FailureID{first[1].ID, first[0].ID, first[1].ID}
	n, err := Admin("other").Discard(ctx, db, ids...)
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	observed, events := captureEvents(t)
	n, err = a.Discard(observed, tx, ids...)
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
	n, err = a.Retry(ctx, db, ids...)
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
	n, err = a.Discard(ctx, db, ids...)
	check(t, err)
	if n != 0 {
		t.Fatal("stale failure discarded a later attempt")
	}
	again, err := a.Failures(ctx, db, rest[0].ID, 2)
	check(t, err)
	if len(again) != 2 || again[0].JobID != first[0].JobID || again[1].JobID != first[1].JobID {
		t.Fatal(again)
	}
	n, err = a.Discard(ctx, db, again[0].ID, again[1].ID, rest[0].ID)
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
	a := Admin("concurrent")
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,failed_at) SELECT 'concurrent','{}',now() FROM generate_series(1,50)`)
	check(t, err)
	failures, err := a.Failures(ctx, db, 0, 50)
	check(t, err)
	var ids []FailureID
	for _, f := range failures {
		ids = append(ids, f.ID)
	}
	reverse := slices.Clone(ids)
	slices.Reverse(reverse)
	type result struct {
		n   int64
		err error
	}
	done := make(chan result, 2)
	go func() { n, err := a.Discard(ctx, db, reverse...); done <- result{n, err} }()
	go func() { n, err := a.Retry(ctx, db, ids...); done <- result{n, err} }()
	x, y := <-done, <-done
	check(t, x.err)
	check(t, y.err)
	if x.n+y.n != 50 || x.n*y.n != 0 {
		t.Fatal(x, y)
	}
}

func TestUpgradeFailureAdministration(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	ctx := t.Context()
	r := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	check(t, r.Forward(ctx, 2))
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,failed_at,last_error,attempts)
 VALUES('legacy','null',now(),'legacy error',5)`)
	check(t, err)
	check(t, r.Forward(ctx, 1))
	a := Admin("legacy")
	failures, err := a.Failures(ctx, db, 0, 1)
	check(t, err)
	if len(failures) != 1 || failures[0].LastError != "legacy error" || failures[0].ID < 1 {
		t.Fatal(failures)
	}
	if err := r.Rollback(ctx, 1); err == nil {
		t.Fatal("lost a failure during rollback")
	}
	_, err = a.Retry(ctx, db, failures[0].ID)
	check(t, err)
	check(t, a.Pause(ctx, db))
	if err := r.Rollback(ctx, 1); err == nil {
		t.Fatal("lost pause during rollback")
	}
	check(t, a.Resume(ctx, db))
	check(t, r.Rollback(ctx, 1))
	check(t, r.Migrate(ctx))
	stats, err := a.Stats(ctx, db)
	check(t, err)
	if stats.Ready != 1 {
		t.Fatal(stats)
	}
}

func TestLatencyBounds(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Admin = "archive"
	for _, stamp := range []string{"1600-01-01 UTC", "-infinity"} {
		t.Run(stamp, func(t *testing.T) {
			_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,available_at)
 VALUES ('archive','{}',$1::text::timestamptz)`, stamp)
			check(t, err)
			stats, err := q.Stats(ctx, db)
			check(t, err)
			if stats.Ready != 1 || stats.Latency != time.Duration(1<<63-1) || !strings.HasPrefix(stats.HumanLatency(), "at least 292 years") {
				t.Error(stats)
			}
			_, err = q.ClearReady(ctx, db)
			check(t, err)
		})
	}
}
