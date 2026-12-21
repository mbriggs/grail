package cache_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestNamespaceStats(t *testing.T) {
	t.Parallel()
	t.Run("sqlite", func(t *testing.T) {
		p, other := sqliteStores(t)
		other.Namespace = "other"
		check(t, other.Set(t.Context(), "x", nil, 0))
		exerciseStats(t, p.Local())
	})
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cache.Migrations())
		other := cache.Store{DB: pg.Wrap(db), Namespace: "other"}
		check(t, other.Set(t.Context(), "x", nil, 0))
		exerciseStats(t, cache.Store{DB: pg.Wrap(db)}.Local())
	})
}

func exerciseStats(t *testing.T, p cache.Local) {
	ctx := t.Context()
	snapshot := func() cache.ShardStats {
		t.Helper()
		stats, err := p.Stats(ctx)
		check(t, err)
		if _, ok := stats["default"]; !ok || len(stats) != 1 {
			t.Fatal(stats)
		}
		return stats["default"]
	}
	if s := snapshot(); s != (cache.ShardStats{}) {
		t.Fatal(s)
	}
	_, err := p.Fetch(ctx, "a", cache.FetchOptions{}, func(context.Context) ([]byte, error) {
		if s := snapshot(); s != (cache.ShardStats{Refreshing: 1, Bytes: 2}) {
			t.Fatal(s)
		}
		return []byte("abc"), nil
	})
	check(t, err)
	check(t, p.Set(ctx, "gap", nil, 0))
	check(t, p.WithVersion("v").Set(ctx, "b", nil, time.Microsecond))
	_, err = p.Delete(ctx, "gap")
	check(t, err)
	time.Sleep(time.Millisecond)
	if s := snapshot(); s.Entries != 2 || s.Expired != 1 || s.Bytes != 8 || s.Refreshing != 0 || s.OldestAge == nil || *s.OldestAge < time.Millisecond {
		t.Fatal(s)
	}
}

func TestShardedStats(t *testing.T) {
	t.Parallel()
	a, _ := sqliteStores(t)
	b, _ := sqliteStores(t)
	p, err := cache.NewSharded(map[string]cache.Store{"a": a, "b": b})
	check(t, err)
	ctx := t.Context()
	check(t, b.Set(ctx, "x", nil, 0))
	v := cache.Typed[string](p.Local(), nil)
	stats, err := v.Stats(ctx)
	check(t, err)
	if len(stats) != 2 || stats["a"].Entries != 0 || stats["b"].Entries != 1 {
		t.Fatal(stats)
	}
	check(t, cachePool(t, a).Close())
	stats, err = v.Stats(ctx)
	var shard *cache.ShardError
	if !errors.As(err, &shard) || shard.Name != "a" || len(stats) != 1 || stats["b"].Entries != 1 {
		t.Fatal(stats, err)
	}
}
