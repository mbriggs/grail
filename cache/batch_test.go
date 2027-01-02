package cache_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime/pprof"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestFetchBatchEngines(t *testing.T) {
	testcases.RunEngines(t, postgresBatch, func(t *testing.T) { a, _ := sqliteStores(t); cachePool(t, a).SetMaxOpenConns(4); exerciseBatch(t, a) })
	t.Run("Memory", checkMemoryBatch)
}

func exerciseBatch(t *testing.T, store cache.Backend) {
	t.Run("concurrent prune", func(t *testing.T) { batchLeaseRace(t, store) })
	// These steps once took more than five seconds on a crowded Linux machine, and nobody
	// knows why. The stacks tell whether one waits for a lock or for its turn.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	stuck := time.AfterFunc(4*time.Second, func() { _ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 2) })
	defer stuck.Stop()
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
	store, err := cache.OpenSQLiteMemory(t.Context())
	check(t, err)
	defer func() { check(t, store.Close()) }()
	exerciseBatch(t, store)
	other, err := cache.OpenSQLiteMemory(t.Context())
	check(t, err)
	defer func() { check(t, other.Close()) }()
	if _, hit, err := other.Get(t.Context(), "hot"); hit || err != nil {
		t.Fatal(hit, err)
	}
}

// Hold the first loader past expiry. Pruning must evict the expired row
// while a second loader owns the lease, and late publication must lose.
func batchLeaseRace(t *testing.T, store cache.Backend) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	v := cache.Typed(store, cache.Text[string]{})
	check(t, v.Set(ctx, "expired", "old", time.Microsecond))
	started, claimed, pruned, published := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	wait := func(done <-chan struct{}) error {
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	fetch := func(label string, lease time.Duration, ready, release chan struct{}) error {
		_, err := v.FetchBatch(ctx, []string{"contended"}, cache.FetchOptions{TTL: time.Minute, Lease: lease}, func(context.Context, []string) (map[string]string, error) {
			close(ready)
			return map[string]string{"contended": label}, wait(release)
		})
		return err
	}
	actors := sim.Actors{Do: func(ctx context.Context, step sim.Step) error {
		switch step.Actor {
		case 0:
			return fetch("late", 20*time.Millisecond, started, published)
		case 1:
			defer close(published)
			if err := wait(started); err != nil {
				return err
			}
			return fetch("winner", time.Minute, claimed, pruned)
		default:
			defer close(pruned)
			if err := wait(claimed); err != nil {
				return err
			}
			n, err := store.Local().Prune(ctx, cache.Limits{}, 10)
			if err == nil && n != 1 {
				return fmt.Errorf("pruned %d rows, want one", n)
			}
			return err
		}
	}}
	check(t, actors.Replay(ctx, 3, 1))
	got, hit, err := v.Get(ctx, "contended")
	if err != nil || !hit || got != "winner" {
		t.Fatal(got, hit, err)
	}
}
