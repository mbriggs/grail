package cache_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestPostgresShards(t *testing.T) {
	t.Parallel()
	stores := map[string]cache.Store{}
	counters := map[string]*observedQueries{}
	for _, name := range []string{"node2", "node1", "node3"} {
		db := &observedQueries{DB: testdb.Postgres(t, cache.Migrations())}
		stores[name] = cache.Store{DB: pg.Wrap(db)}
		counters[name] = db
	}
	s, err := cache.NewSharded(stores)
	check(t, err)
	ctx := t.Context()
	check(t, s.SetMulti(ctx, map[string][]byte{"1": nil, "2": nil, "3": nil, "5": nil, "6": nil}, 0))
	for name, counter := range counters {
		if counter.calls != 1 {
			t.Fatal(name, counter.calls)
		}
	}
	hits, err := s.GetMulti(ctx, "1", "2", "3", "5", "6")
	check(t, err)
	if len(hits) != 5 {
		t.Fatal(hits)
	}
	for name, counter := range counters {
		if counter.calls != 2 {
			t.Fatal(name, counter.calls)
		}
	}
	if n, deleteMultiErr := s.DeleteMulti(ctx, "1", "1", "2", "3", "5", "6"); n != 5 || deleteMultiErr != nil {
		t.Fatal(n, deleteMultiErr)
	}
	for name, counter := range counters {
		if counter.calls != 3 {
			t.Fatal(name, counter.calls)
		}
	}
	// Use the underlying concurrent pools for the contention tests.
	for name, db := range counters {
		stores[name] = cache.Store{DB: pg.Wrap(db.DB)}
	}
	s, err = cache.NewSharded(stores)
	check(t, err)
	exerciseShards(t, s, func(name string) cache.Store { return stores[name] })
	exerciseValues(t, s.Local(), cache.Typed(s, cache.JSON[cachedCard]{}))
}

func TestSQLiteShards(t *testing.T) {
	t.Parallel()
	stores := make(map[string]cache.Store)
	for _, name := range []string{"node1", "node2", "node3"} {
		db, _ := sqliteStores(t)
		stores[name] = db
	}
	s, err := cache.NewSharded(stores)
	check(t, err)
	exerciseShards(t, s, func(name string) cache.Store { return stores[name] })
	exerciseValues(t, s.Local(), cache.Typed(s, cache.JSON[cachedCard]{}))
}

func exerciseShards(t *testing.T, s cache.Sharded, physical func(string) cache.Store) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	keys := []string{"5", "1", "3"} // Solid Cache's three-node destinations.
	versions := map[string]string{"5": "v1", "1": "", "3": "\x00"}
	typed := cache.Typed(s.Local(), cache.Text[string]{})
	var order []string
	hits, err := typed.FetchMulti(ctx, []string{"5", "1", "3", "5"}, cache.FetchOptions{}, func(ctx context.Context, key string) (string, error) {
		order = append(order, key)
		return key, nil
	})
	if err != nil || len(hits) != 3 || !slices.Equal(keys, order) {
		t.Fatal(hits, err, order)
	}
	for i, key := range keys {
		name := fmt.Sprintf("node%d", i+1)
		if s.ShardFor(key) != name {
			t.Fatal(key, name)
		}
		for _, node := range []string{"node1", "node2", "node3"} {
			got, ok, getErr := cache.Typed(physical(node), cache.Text[string]{}).Get(ctx, key)
			if getErr != nil || ok != (node == name) || ok && got != key {
				t.Fatal(node, key, got, ok, getErr)
			}
		}
	}
	entries := map[string]cache.Versioned[[]byte]{}
	for k, v := range versions {
		entries[k] = cache.Versioned[[]byte]{Version: v, Value: []byte("v" + k)}
	}
	check(t, s.SetVersions(ctx, entries, time.Minute))
	direct, err := s.GetVersions(ctx, versions)
	check(t, err)
	if len(direct) != 3 || string(direct["5"]) != "v5" {
		t.Fatal(direct)
	}
	values, err := s.Local().GetVersions(ctx, versions)
	check(t, err)
	for _, key := range keys {
		if string(values[key]) != "v"+key {
			t.Fatal(values)
		}
		if ok, existsErr := s.WithVersion("new").Exists(ctx, key); existsErr != nil || ok {
			t.Fatal(key, ok, existsErr)
		}
		if ok, setIfAbsentErr := s.SetIfAbsent(ctx, key, nil, 0); setIfAbsentErr != nil || ok {
			t.Fatal(key, ok, setIfAbsentErr)
		}
	}
	_, err = s.FetchVersions(ctx, versions, cache.FetchOptions{}, func(context.Context, string) ([]byte, error) { return nil, errors.New("unexpected load") })
	check(t, err)
	if n, clearErr := s.Clear(ctx); n != 3 || clearErr != nil {
		t.Fatal(n, clearErr)
	}
	check(t, s.SetMulti(ctx, map[string][]byte{"5": nil, "18": nil, "1": nil, "2": nil, "3": nil, "6": nil}, 0))
	if n, pruneErr := s.Prune(ctx, cache.Limits{MaxEntries: 1}, 1); n != 3 || pruneErr != nil {
		t.Fatal(n, pruneErr)
	}
	if n, clearErr := s.Clear(ctx); n != 3 || clearErr != nil {
		t.Fatal(n, clearErr)
	}

	key := strings.Repeat("long\x00", 600)
	failure := errors.New("loader")
	_, err = s.Fetch(ctx, key, cache.FetchOptions{}, func(context.Context) ([]byte, error) { return nil, failure })
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var wg sync.WaitGroup
	contending := simultaneousMisses(t, ctx)
	for range fetchers {
		wg.Go(func() {
			data, err := s.WithVersion("rev").Fetch(contending, key, cache.FetchOptions{}, func(context.Context) ([]byte, error) {
				calls.Add(1)
				return []byte("ok"), nil
			})
			if err != nil || string(data) != "ok" {
				t.Error(string(data), err)
			}
			if _, err := s.Increment(ctx, key, time.Hour); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	node := physical(s.ShardFor(key))
	if data, ok, err := node.WithVersion("rev").Get(ctx, key); err != nil || !ok || string(data) != "ok" {
		t.Fatal(data, ok, err)
	}
	if n, err := node.Decrement(ctx, key, time.Hour); err != nil || n != fetchers-1 {
		t.Fatal(n, err)
	}
	if ok, err := typed.Delete(ctx, key); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := s.Delete(ctx, key); err != nil || ok {
		t.Fatal("deleted key still present", ok, err)
	}
	if n, found, err := s.ReadCounter(ctx, key); err != nil || !found || n != fetchers-1 {
		t.Fatal(n, err)
	}
}

func TestShardFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, _ := sqliteStores(t)
	b, _ := sqliteStores(t)
	s, err := cache.NewSharded(map[string]cache.Store{"node1": a, "node2": b})
	check(t, err)
	check(t, cachePool(t, a).Close())
	failed := func(err error) {
		t.Helper()
		var failure *cache.ShardError
		if !errors.As(err, &failure) || failure.Name != "node1" || !strings.Contains(err.Error(), "node1") || failure.Err == nil || !errors.Is(err, failure.Err) {
			t.Fatal(err)
		}
	}
	failed(s.SetMulti(ctx, map[string][]byte{"3": nil, "1": []byte("healthy")}, 0))
	if data, ok, getErr := s.Get(ctx, "1"); getErr != nil || !ok || string(data) != "healthy" {
		t.Fatal(data, ok, getErr)
	}
	if _, ok, getErr := b.Get(ctx, "3"); getErr != nil || ok {
		t.Fatal("rerouted key", ok, getErr)
	}
	hits, err := s.GetMulti(ctx, "1", "3")
	failed(err)
	if hits != nil {
		t.Fatal("partial read", hits)
	}
	_, err = s.FetchMulti(ctx, []string{"3", "1"}, cache.FetchOptions{}, func(context.Context, string) ([]byte, error) {
		t.Fatal("ran loader after failed read")
		return nil, nil
	})
	failed(err)
	n, err := s.Clear(ctx)
	failed(err)
	if n != 1 {
		t.Fatal(n)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if err := s.SetMulti(canceled, map[string][]byte{"1": nil}, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestMixedShards(t *testing.T) {
	t.Parallel()
	a, _ := sqliteStores(t)
	b, _ := sqliteStores(t)
	stores := map[string]cache.Store{
		"node1": a,
		"node2": {DB: pg.Open(testdb.Postgres(t, cache.Migrations()))},
		"node3": b,
	}
	s, err := cache.NewSharded(stores)
	check(t, err)
	exerciseShards(t, s, func(name string) cache.Store { return stores[name] })
}
