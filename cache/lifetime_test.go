package cache_test

import (
	"context"
	"math"
	"testing"
	"time"

	"grail/cache"
	"grail/internal/testdb"
)

func TestCacheLifetime(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cache.Migrations())
		store := cache.Postgres{DB: db}
		check(t, store.Set(ctx, "long", []byte("live"), 0))
		_, err := db.Exec(ctx, "UPDATE grail_cache.entries SET expires_at='9999-01-01',created_at='1500-01-01'")
		check(t, err)
		if v, ok, err := store.Local().Get(ctx, "long"); err != nil || !ok || string(v) != "live" {
			t.Errorf("far expiry %q %v %v", v, ok, err)
		}
		stats, err := store.Stats(ctx)
		check(t, err)
		if age := stats["default"].OldestAge; age == nil || *age != math.MaxInt64 {
			t.Errorf("age %v", age)
		}
		exerciseFIFO(t, store, func() {
			_, err := db.Exec(ctx, "UPDATE grail_cache.entries SET created_at=statement_timestamp()-interval '1 day'")
			check(t, err)
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		store, _ := sqliteStores(t)
		exerciseFIFO(t, store, func() {
			_, err := store.DB.ExecContext(ctx, "UPDATE grail_cache_entries SET created_at=0")
			check(t, err)
		})
	})
}

func exerciseFIFO(t *testing.T, store interface {
	Set(context.Context, string, []byte, time.Duration) error
	Fetch(context.Context, string, cache.FetchOptions, func(context.Context) ([]byte, error)) ([]byte, error)
	Prune(context.Context, cache.Limits, int) (int64, error)
	Get(context.Context, string) ([]byte, bool, error)
}, age func()) {
	ctx := t.Context()
	_, err := store.Prune(ctx, cache.Limits{MaxAge: time.Hour}, 10)
	check(t, err)
	for _, k := range []string{"set", "fetch"} {
		check(t, store.Set(ctx, k, nil, 0))
	}
	age()
	check(t, store.Set(ctx, "new", nil, 0))
	check(t, store.Set(ctx, "set", []byte("fresh"), time.Hour))
	_, err = store.Fetch(ctx, "fetch", cache.FetchOptions{Force: true, TTL: time.Hour}, func(context.Context) ([]byte, error) { return []byte("fresh"), nil })
	check(t, err)
	for _, k := range []string{"set", "fetch"} {
		if v, ok, err := store.Get(ctx, k); err != nil || !ok || string(v) != "fresh" {
			t.Fatal(k, v, ok, err)
		}
	}
	if n, err := store.Prune(ctx, cache.Limits{MaxAge: time.Hour}, 10); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, ok, err := store.Get(ctx, "new"); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
