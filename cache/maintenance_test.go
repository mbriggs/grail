package cache_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestMaintenanceBacklog(t *testing.T) {
	t.Parallel()
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cache.Migrations())
		exerciseBacklog(t, cache.Store{DB: pg.Wrap(db)}, func() {
			_, err := db.Exec(t.Context(), "UPDATE grail_cache.entries SET created_at=now()-interval '2 hours'")
			check(t, err)
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		store, _ := sqliteStores(t)
		exerciseBacklog(t, store, func() {
			_, err := store.DB.Exec(t.Context(), "UPDATE grail_cache_entries SET created_at=0")
			check(t, err)
		})
	})
}

// Match the three write bursts in testdata/expiry.rb. Grail also has a
// leased entry in front of the backlog and a fourth burst above capacity.
func exerciseBacklog(t *testing.T, store interface {
	Set(context.Context, string, []byte, time.Duration) error
	Fetch(context.Context, string, cache.FetchOptions, func(context.Context) ([]byte, error)) ([]byte, error)
	Prune(context.Context, cache.Limits, int) (int64, error)
	Stats(context.Context) (cache.Stats, error)
	Get(context.Context, string) ([]byte, bool, error)
}, age func()) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	set := func(i int) { check(t, store.Set(ctx, fmt.Sprint(i), []byte("v"), 0)) }
	for i := range 25 {
		set(i)
	}
	age()
	_, err := store.Fetch(t.Context(), "0", cache.FetchOptions{Force: true}, func(context.Context) ([]byte, error) {
		sweep := cache.Maintenance{Limits: cache.Limits{MaxAge: time.Hour, MaxEntries: 12}, Batch: 4, MaxBatches: 2, Interval: time.Millisecond}
		pages := 0
		err := sweep.Run(ctx, func(ctx context.Context, l cache.Limits, batch int) (int64, error) {
			if pages%2 == 0 {
				for j := range 4 {
					set(25 + 2*pages + j)
				}
			}
			n, err := store.Prune(ctx, l, batch)
			check(t, err)
			pages++
			if n != 4 {
				t.Fatalf("page %d removed %d", pages, n)
			}
			if pages%2 == 0 || pages == 7 {
				stats, err := store.Stats(ctx)
				check(t, err)
				s := stats["default"]
				if s.Refreshing != 1 || s.Entries != 1+max(12, 24-2*int64(pages)) {
					t.Fatal(pages, s)
				}
			}
			if pages == 7 {
				cancel()
			}
			return n, nil
		})
		if !errors.Is(err, context.Canceled) || pages != 7 {
			t.Fatal(pages, err)
		}
		return []byte("fresh"), nil
	})
	check(t, err)
	for i := range 41 {
		v, ok, err := store.Get(t.Context(), fmt.Sprint(i))
		if err != nil || ok != (i == 0 || i >= 29) || i == 0 && string(v) != "fresh" {
			t.Fatal(i, ok, string(v), err)
		}
	}
}

func TestMaintenanceLockTimeout(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, err := db.Acquire(ctx)
	check(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, "SET lock_timeout='20ms'")
	check(t, err)
	store := cache.Store{DB: pg.Wrap(conn)}
	for _, k := range []string{"a", "b"} {
		check(t, store.Set(ctx, k, nil, 0))
	}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, "LOCK TABLE grail_cache.entries IN ACCESS EXCLUSIVE MODE")
	check(t, err)
	m := cache.Maintenance{Limits: cache.Limits{MaxEntries: 1}, Batch: 1, Interval: time.Millisecond}
	err = m.Run(ctx, store.Prune)
	if pg, ok := errors.AsType[*pgconn.PgError](err); !ok || pg.Code != "55P03" {
		t.Fatal(err)
	}
	retries := 0
	m.Retry = func(err error) bool {
		pg, ok := errors.AsType[*pgconn.PgError](err)
		if !ok || pg.Code != "55P03" {
			return false
		}
		retries++
		check(t, tx.Rollback(ctx))
		return true
	}
	ctx = cache.WithObserver(ctx, func(_ context.Context, e cache.Event) {
		if e.Kind == cache.Prune && e.Affected == 1 {
			cancel()
		}
	})
	if err := m.Run(ctx, store.Prune); !errors.Is(err, context.Canceled) || retries != 1 {
		t.Fatal(err, retries)
	}
}

func TestMaintenancePolicy(t *testing.T) {
	t.Parallel()
	failure := errors.New("permanent")
	calls := 0
	prune := func(context.Context, cache.Limits, int) (int64, error) { calls++; return 0, failure }
	for _, m := range []cache.Maintenance{
		{Batch: 1},
		{Interval: time.Second},
		{Batch: 1, Interval: time.Second, MaxBatches: -1},
		{Batch: 1, Interval: time.Second, Limits: cache.Limits{MaxBytes: -1}},
	} {
		if err := m.Run(t.Context(), prune); err == nil || calls != 0 {
			t.Fatal(m, err, calls)
		}
	}
	m := cache.Maintenance{Batch: 1, Interval: time.Second, Retry: func(err error) bool { return false }}
	if err := m.Run(t.Context(), nil); err == nil {
		t.Fatal("missing prune accepted")
	}
	if err := m.Run(t.Context(), prune); !errors.Is(err, failure) || calls != 1 {
		t.Fatal(err, calls)
	}
}

// The guide's Retry has to survive what it was written for.
func TestMaintenanceSurvivesLostConnection(t *testing.T) {
	t.Parallel()
	pool := testdb.Postgres(t, cache.Migrations())
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	var failures []error
	m := cache.Maintenance{Batch: 1, Interval: 10 * time.Millisecond, Retry: func(err error) bool {
		failures = append(failures, err)
		return true
	}}
	runs := 0
	err := m.Run(ctx, func(ctx context.Context, limits cache.Limits, batch int) (int64, error) {
		var n int64
		err := pg.Wrap(pool).Transaction(ctx, func(tx record.Tx) error {
			if runs++; runs == 1 {
				_, _ = tx.Exec(ctx, "SELECT pg_terminate_backend(pg_backend_pid())")
			}
			var err error
			n, err = cache.Store{DB: tx}.Prune(ctx, limits, batch)
			return err
		})
		if runs == 2 {
			stop()
		}
		return n, err
	})
	if !errors.Is(err, context.Canceled) || runs != 2 || len(failures) != 1 || record.IsRetryable(failures[0]) {
		t.Fatal(err, runs, failures)
	}
}
