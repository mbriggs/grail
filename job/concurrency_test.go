package job

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestConcurrencyOptions(t *testing.T) {
	t.Parallel()
	for _, c := range []Concurrency{{Limit: 1}, {Key: "a", Limit: -1}, {Key: "a", Duration: time.Nanosecond}} {
		if _, err := c.columns("q"); err == nil {
			t.Fatal(c)
		}
	}
	a, _ := (Concurrency{Key: "b/c"}).columns("a")
	b, _ := (Concurrency{Key: "c", Group: "a/b"}).columns("other")
	if bytes.Equal(a[0].([]byte), b[0].([]byte)) {
		t.Fatal("group and key collided")
	}
}

func TestConcurrencyAdmission(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "reports"
	limit := Options{Concurrency: Concurrency{Key: "account-1", Limit: 2}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2, 3, 4}, limit))
		urgent := limit
		urgent.Priority = -1
		check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 5, urgent))
		discard := limit
		discard.Concurrency.DiscardOnConflict = true
		check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{6, 7}, discard))
		return q.EnqueueWith(ctx, pg.WrapTx(tx), 8, Options{Concurrency: Concurrency{Key: "account-2"}})
	}))
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 3 || stats.Blocked != 3 {
		t.Fatalf("admission counts %+v, want 3 ready and 3 blocked", stats)
	}
	var got []int
	for {
		worked, err := pollOne(ctx, db, q.Handle(func(_ context.Context, _ int64, n int) error { got = append(got, n); return nil }))
		check(t, err)
		if !worked {
			break
		}
	}
	if !slices.Equal(got, []int{1, 5, 2, 3, 4, 8}) {
		t.Fatal(got)
	}
}

func TestConcurrencyGroupsAndClearing(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const a Queue[int] = "a"
	const b Queue[int] = "b"
	opts := Options{Concurrency: Concurrency{Group: "shared", Key: "key"}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, a.EnqueueWith(ctx, pg.WrapTx(tx), 1, opts))
		check(t, b.EnqueueWith(ctx, pg.WrapTx(tx), 2, opts))
		check(t, a.EnqueueWith(ctx, pg.WrapTx(tx), 3, opts))
		return b.EnqueueWith(ctx, pg.WrapTx(tx), 4, Options{Concurrency: Concurrency{Key: "key"}})
	}))
	for _, q := range []Queue[int]{a, b} {
		stats, err := q.Stats(ctx, pg.Wrap(db))
		check(t, err)
		if stats.Ready != 1 || stats.Blocked != 1 {
			t.Fatal(q, stats)
		}
	}
	n, err := a.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	stats, err := b.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 2 || stats.Blocked != 0 {
		t.Fatal(stats)
	}
	_, err = a.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	n, err = b.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	if n != 2 {
		t.Fatal(n)
	}
	stats, err = a.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 1 || stats.Blocked != 0 {
		t.Fatal(stats)
	}
}

func TestConcurrencyWorkers(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const q Queue[int] = "limited"
	opts := Options{Concurrency: Concurrency{Key: "shared", Limit: 3}}
	results := make(chan error, 16)
	var group sync.WaitGroup
	for i := range 16 {
		group.Go(func() {
			results <- pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueWith(ctx, pg.WrapTx(tx), i, opts) })
		})
	}
	group.Wait()
	for range 16 {
		check(t, <-results)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 3 || stats.Blocked != 13 {
		t.Fatal(stats)
	}
	arrived := make(chan struct{}, 3)
	release := make(chan struct{})
	for range 3 {
		group.Go(func() {
			worked, performOneErr := pollOne(ctx, db, q.Handle(func(ctx context.Context, _ int64, _ int) error {
				arrived <- struct{}{}
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}))
			if !worked && performOneErr == nil {
				performOneErr = errors.New("missing claim")
			}
			results <- performOneErr
		})
	}
	for range 3 {
		select {
		case <-arrived:
		case resultsErr := <-results:
			t.Fatal(resultsErr)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	stats, err = q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Claimed != 3 || stats.Blocked != 13 {
		t.Fatal(stats)
	}
	if worked, workOneTxErr := pollOne(ctx, db, q.HandleTx(func(context.Context, record.Tx, int64, int) error { t.Fatal("over limit"); return nil })); worked || workOneTxErr != nil {
		t.Fatal(worked, workOneTxErr)
	}
	close(release)
	group.Wait()
	for range 3 {
		check(t, <-results)
	}
	stats, err = q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 3 || stats.Blocked != 10 {
		t.Fatal(stats)
	}
}

func TestConcurrencyExpiry(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const a Queue[int] = "slow"
	const b Queue[int] = "fast"
	opts := Options{Concurrency: Concurrency{Key: "x", Group: "both"}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, a.EnqueueWith(ctx, pg.WrapTx(tx), 1, opts))
		return b.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{2, 3}, opts)
	}))
	check(t, a.Pause(ctx, pg.Wrap(db)))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
	check(t, err)
	first, err := take(ctx, pg.Wrap(db), string(b), 0)
	check(t, err)
	if string(first.payload) != "2" {
		t.Fatal(first)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
	check(t, err)
	check(t, a.Resume(ctx, pg.Wrap(db)))
	if _, takeErr := take(ctx, pg.Wrap(db), string(a), 0); !errors.Is(takeErr, sql.ErrNoRows) {
		t.Fatal("stole live lease", takeErr)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE id=$1", first.id)
	check(t, err)
	second, err := take(ctx, pg.Wrap(db), string(a), 0)
	check(t, err)
	if string(second.payload) != "1" {
		t.Fatal(second)
	}
	if applyErr := first.apply(ctx, pg.Wrap(db), resolution{}); !errors.Is(applyErr, ErrClaimLost) {
		t.Fatal("stale owner completed", applyErr)
	}
	if renewErr := first.renew(ctx, pg.Wrap(db)); !errors.Is(renewErr, ErrClaimLost) {
		t.Fatal("stale owner renewed", renewErr)
	}
	stats, err := b.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Blocked != 2 || stats.Ready != 0 {
		t.Fatal(stats)
	}
	check(t, second.apply(ctx, pg.Wrap(db), resolution{}))
	stats, err = b.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Blocked != 1 || stats.Ready != 1 {
		t.Fatal(stats)
	}
}

func TestConcurrencyMigration(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	const q Queue[int] = "migrate"
	opts := Options{Concurrency: Concurrency{Key: "key"}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueWith(ctx, pg.WrapTx(tx), 1, opts) }))
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		opts.Concurrency.Limit = 2
		return q.EnqueueWith(ctx, pg.WrapTx(tx), 2, opts)
	})
	check(t, err)
	refuseUninstall(t, db)
	n, err := q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	if n != 2 {
		t.Fatal("lost queue", n)
	}
	check(t, r.To(ctx, 0))
	check(t, r.Migrate(ctx))
}

func TestConcurrencyRetries(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "reports"
	opt := Options{Concurrency: Concurrency{Key: "customer"}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2, 3}, opt) }))
	failure := errors.New("offline")
	r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "offline", Attempts: 2, Wait: Fixed(time.Hour, 0), Match: func(error) bool { return true }}}}
	var ids []int
	run := func(want error) {
		t.Helper()
		worked, err := pollOne(ctx, db, r.HandleTx(func(_ context.Context, _ record.Tx, _ int64, v int) error {
			ids = append(ids, v)
			return want
		}))
		if !worked || !errors.Is(err, want) {
			t.Fatal(worked, err)
		}
	}
	assert := func(ready, blocked, scheduled, failed int64) {
		t.Helper()
		stats, err := q.Stats(ctx, pg.Wrap(db))
		check(t, err)
		stats.Latency = 0
		if stats != (Stats{Ready: ready, Blocked: blocked, Scheduled: scheduled, Failed: failed}) {
			t.Fatal(stats)
		}
	}
	run(failure)
	assert(1, 1, 1, 0)
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE attempts>0")
	check(t, err)
	run(nil)
	assert(1, 1, 0, 0)
	run(failure)
	assert(1, 0, 0, 1)
	page, err := q.Failures(ctx, pg.Wrap(db), 0, 10)
	check(t, err)
	n, err := q.Retry(ctx, pg.Wrap(db), page[0].ID)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	assert(1, 1, 0, 0)
	run(nil)
	run(nil)
	assert(0, 0, 0, 0)
	if !slices.Equal(ids, []int{1, 2, 1, 3, 1}) {
		t.Fatal(ids)
	}
}

func TestConcurrencySchedulesAndRollback(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "scheduled"
	opt := Options{At: time.Now().Add(time.Hour), Concurrency: Concurrency{Key: "customer", DiscardOnConflict: true}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, q.EnqueueAllWith(ctx, pg.WrapTx(tx), []int{1, 2}, opt))
		opt.At = time.Time{}
		return q.EnqueueWith(ctx, pg.WrapTx(tx), 3, opt)
	}))
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Scheduled != 2 || stats.Ready != 1 {
		t.Fatal(stats)
	}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	n, err := q.clearReady(ctx, pg.WrapTx(tx))
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	check(t, tx.Rollback(ctx))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	var got []int
	for range 2 {
		_, performOneErr := pollOne(ctx, db, q.Handle(func(_ context.Context, _ int64, i int) error { got = append(got, i); return nil }))
		check(t, performOneErr)
	}
	if !slices.Equal(got, []int{3}) {
		t.Fatal(got)
	}
	stats, err = q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats != (Stats{}) {
		t.Fatal(stats)
	}
}

func TestMixedKeyBatches(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const q Queue[int] = "exports"
	batch := []Entry[int]{
		{Value: 1, Options: Options{Concurrency: Concurrency{Key: "a"}}},
		{Value: 2, Options: Options{Concurrency: Concurrency{Key: "b", Limit: 2}}},
		{Value: 3, Options: Options{At: time.Now().Add(time.Hour)}},
		{Value: 4},
	}
	results := make(chan error, 8)
	for i := range 8 {
		go func() {
			entries := slices.Clone(batch)
			if i%2 == 1 {
				slices.Reverse(entries)
			}
			results <- pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueBatch(ctx, pg.WrapTx(tx), entries) })
		}()
	}
	for range 8 {
		check(t, <-results)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 11 || stats.Blocked != 13 || stats.Scheduled != 8 {
		t.Fatal(stats)
	}
	n, err := q.clearReady(ctx, pg.Wrap(db))
	check(t, err)
	if n != 11 {
		t.Fatal(n)
	}
	stats, err = q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 3 || stats.Blocked != 10 || stats.Scheduled != 8 {
		t.Fatal(stats)
	}
}

func TestConcurrencyScheduledPriority(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[int] = "print"
	opts := Options{Concurrency: Concurrency{Key: "printer"}, At: time.Now().Add(time.Hour)}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, n := range []int32{1, 2, 3} {
			opts.Priority = -n
			check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), int(n), opts))
		}
		_, err := tx.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
		return err
	}))
	var got []int
	for {
		worked, err := pollOne(ctx, db, q.Handle(func(_ context.Context, _ int64, v int) error { got = append(got, v); return nil }))
		check(t, err)
		if !worked {
			break
		}
	}
	if !slices.Equal(got, []int{3, 2, 1}) {
		t.Fatal(got)
	}
}
