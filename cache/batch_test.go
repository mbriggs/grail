//go:build !grail_sqlite

package cache_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestFetchBatchEngines(t *testing.T) {
	testcases.RunEngines(t, func(t *testing.T) { exerciseBatch(t, cache.Postgres{DB: testdb.Postgres(t, cache.Migrations())}) }, func(t *testing.T) { a, _ := sqliteStores(t); exerciseBatch(t, a) })
	t.Run("Memory", checkMemoryBatch)
}

func exerciseBatch(t *testing.T, store cache.Store) {
	t.Run("concurrent prune", func(t *testing.T) {
		values := cache.Typed(store, cache.Text[string]{})
		actors := sim.Actors{Do: func(ctx context.Context, s sim.Step) error {
			if s.Actor == 0 {
				_, err := store.Local().Prune(ctx, cache.Limits{}, 10)
				return err
			}
			got, err := values.FetchBatch(ctx, []string{"contended"}, cache.FetchOptions{TTL: time.Minute, Lease: time.Second}, func(context.Context, []string) (map[string]string, error) {
				return map[string]string{"contended": "result"}, nil
			})
			if err != nil {
				return err
			}
			if got["contended"] != "result" {
				return errors.New("lost batch result")
			}
			return nil
		}}
		check(t, actors.Replay(t.Context(), 4, 2))
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	values := cache.Typed(store, cache.Text[string]{}).WithVersion("1")
	check(t, values.Set(ctx, "hot", "old", time.Hour))
	local := values.Local()
	opts := cache.FetchOptions{TTL: time.Hour}
	t.Run("published between lookup and claim", func(t *testing.T) {
		// Publish a competing result at the read boundary on every adapter.
		observed := cache.WithObserver(ctx, func(_ context.Context, event cache.Event) {
			if event.Kind == cache.ReadMulti {
				check(t, values.Set(ctx, "contested", "winner", time.Hour))
			}
		})
		got, err := values.FetchBatch(observed, []string{"contested"}, opts, func(context.Context, []string) (map[string]string, error) {
			return nil, errors.New("loaded a key already published by another writer")
		})
		check(t, err)
		if len(got) != 1 || got["contested"] != "winner" {
			t.Fatal(got)
		}
	})
	keys := []string{"z", "hot", "a", "z"}
	calls := 0
	load := func(ctx context.Context, missing []string) (map[string]string, error) {
		calls++
		if !slices.Equal(missing, []string{"a", "z"}) {
			t.Fatal(missing)
		}
		missing[0] = "ignored"
		return map[string]string{"z": "last", "a": "first"}, nil
	}
	want := map[string]string{"hot": "old", "a": "first", "z": "last"}
	for _, view := range []cache.Values[string]{local, values.Local(), values} {
		got, err := view.FetchBatch(ctx, keys, opts, load)
		if err != nil || !maps.Equal(got, want) || calls != 1 {
			t.Fatal(got, calls, err)
		}
	}
	if keys[0] != "z" {
		t.Fatal("mutated caller keys")
	}
	check(t, values.Set(ctx, "hot", "changed", time.Hour))
	if old, _, err := local.Get(ctx, "hot"); old != "old" || err != nil {
		t.Fatal(old, err)
	}
	if fresh, _, err := local.Local().Get(ctx, "hot"); fresh != "changed" || err != nil {
		t.Fatal(fresh, err)
	}
	if _, found, err := local.WithVersion("2").Get(ctx, "hot"); found || err != nil {
		t.Fatal(found, err)
	}
	keys = []string{"x", "y"}
	failure := errors.New("loader failed")
	for _, cause := range []error{failure, nil} {
		_, err := values.FetchBatch(ctx, keys, opts, func(context.Context, []string) (map[string]string, error) {
			return map[string]string{"x": "partial", "wrong": "unknown"}, cause
		})
		if err == nil || cause != nil && !errors.Is(err, cause) {
			t.Fatal(err)
		}
		if got, err := values.GetMulti(ctx, keys...); len(got) != 0 || err != nil {
			t.Fatal(got, err)
		}
	}
	// Both failed loads must release their claims. A concurrent write
	// takes precedence over a late publication from the next loader.
	_, err := values.FetchBatch(ctx, keys, opts, func(ctx context.Context, _ []string) (map[string]string, error) {
		check(t, values.Set(ctx, "x", "winner", time.Hour))
		return map[string]string{"x": "late", "y": "second"}, nil
	})
	check(t, err)
	if got, err := values.GetMulti(ctx, keys...); err != nil || got["x"] != "winner" || got["y"] != "second" {
		t.Fatal(got, err)
	}
}

func checkMemoryBatch(t *testing.T) {
	store, err := memory.Open(t.Context())
	check(t, err)
	defer func() { check(t, store.DB.Close()) }()
	exerciseBatch(t, store)
	other, err := memory.Open(t.Context())
	check(t, err)
	defer func() { check(t, other.DB.Close()) }()
	if _, hit, err := other.Get(t.Context(), "hot"); hit || err != nil {
		t.Fatal(hit, err)
	}
}
