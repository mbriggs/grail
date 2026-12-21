package cache_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestCacheEvents(t *testing.T) {
	t.Parallel()
	t.Run("postgres", func(t *testing.T) {
		exerciseEvents(t, cache.Store{DB: pg.Wrap(testdb.Postgres(t, cache.Migrations()))})
	})
	t.Run("sqlite", func(t *testing.T) { a, _ := sqliteStores(t); exerciseEvents(t, a) })
	t.Run("sharded", func(t *testing.T) {
		a, _ := sqliteStores(t)
		b, _ := sqliteStores(t)
		p, err := cache.NewSharded(map[string]cache.Store{"node1": a, "node2": b})
		check(t, err)
		exerciseEvents(t, p)
	})
}

func exerciseEvents(t *testing.T, store interface {
	counters
	Local() cache.Local
}) {
	p := store.Local()
	var events []cache.Event
	ctx := cache.WithObserver(t.Context(), func(_ context.Context, e cache.Event) { events = append(events, e) })
	expect := func(want ...cache.EventKind) []cache.Event {
		t.Helper()
		got := make([]cache.EventKind, len(events))
		for i, e := range events {
			got[i] = e.Kind
			if e.Failed || e.Duration < 0 {
				t.Fatal(e)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %v", events, want)
		}
		result := events
		events = nil
		return result
	}
	check(t, p.Set(ctx, "1", nil, 0))
	check(t, p.SetMulti(ctx, map[string][]byte{"1": nil, "3": nil}, 0))
	if ok, err := p.SetIfAbsent(ctx, "1", nil, 0); ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := p.Exists(ctx, "3"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	_, err := store.Increment(ctx, "counter", time.Minute)
	check(t, err)
	_, err = store.Decrement(ctx, "counter", time.Minute)
	check(t, err)
	e := expect(cache.Write, cache.WriteMulti, cache.Write, cache.Exists, cache.Increment, cache.Decrement)
	if e[1].Count != 2 || e[2].Affected != 0 || e[3].Hits != 1 {
		t.Fatal(e)
	}
	p.Reset()
	_, _, err = p.Get(ctx, "1")
	check(t, err)
	_, err = p.FetchMulti(ctx, []string{"1", "3", "x", "x"}, cache.FetchOptions{}, func(ctx context.Context, key string) ([]byte, error) {
		_, _, getErr := p.Get(ctx, "nested")
		return []byte("loaded"), getErr
	})
	check(t, err)
	e = expect(cache.Read, cache.ReadMulti, cache.Read, cache.Generate, cache.Write)
	if e[0].LocalHits != 0 || e[1].Hits != 2 || e[1].LocalHits != 1 || e[1].Count != 4 || e[1].During != cache.FetchMulti || e[2].During != "" || e[3].During != cache.FetchMulti || e[4].Affected != 1 {
		t.Fatal(e)
	}
	_, err = p.Fetch(ctx, "x", cache.FetchOptions{}, func(context.Context) ([]byte, error) { panic("unexpected loader") })
	check(t, err)
	e = expect(cache.Read, cache.FetchHit)
	if e[0].During != cache.Fetch || e[1].LocalHits != 1 {
		t.Fatal(e)
	}
	_, err = p.Delete(ctx, "x")
	check(t, err)
	_, err = p.DeleteMulti(ctx, "1", "3")
	check(t, err)
	_, err = p.Prune(ctx, cache.Limits{}, 2)
	check(t, err)
	_, err = p.Clear(ctx)
	check(t, err)
	e = expect(cache.Delete, cache.DeleteMulti, cache.Prune, cache.Clear)
	if e[0].Affected != 1 || e[1].Affected != 2 {
		t.Fatal(e)
	}
}

func TestObserverFailures(t *testing.T) {
	t.Parallel()
	p, _ := sqliteStores(t)
	p.Namespace = "secret-tenant"
	var log bytes.Buffer
	logger := cache.LogEvents(slog.New(slog.NewJSONHandler(&log, nil)))
	var events []cache.Event
	ctx := cache.WithObserver(t.Context(), func(ctx context.Context, e cache.Event) {
		events = append(events, e)
		logger(ctx, e)
		panic("secret-observer")
	})
	v := cache.Typed[string](p, nil)
	check(t, v.Set(ctx, "secret-key", "secret-value", 0))
	sentinel := errors.New("secret-error")
	_, err := v.Fetch(ctx, "secret-key", cache.FetchOptions{Force: true}, func(context.Context) (string, error) { return "", sentinel })
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if value, ok, err := v.Get(cache.WithObserver(ctx, nil), "secret-key"); err != nil || !ok || value != "secret-value" {
		t.Fatal(value, ok, err)
	}
	if len(events) != 2 || events[1].Kind != cache.Generate || !events[1].Failed || !strings.Contains(log.String(), "generate") || strings.Contains(log.String(), "secret") {
		t.Fatal(events, log.String())
	}
}

func TestFetchLeaseEvents(t *testing.T) {
	t.Parallel()
	p, q := sqliteStores(t)
	var events []cache.Event
	ctx := cache.WithObserver(t.Context(), func(_ context.Context, e cache.Event) { events = append(events, e) })
	v := cache.Typed[string](p, nil)
	check(t, p.Set(t.Context(), "x", []byte("bad frame"), 0))
	_, err := v.Fetch(ctx, "x", cache.FetchOptions{}, func(load context.Context) (string, error) {
		// Keep the other writer's event out of the observed fetch.
		return "lost", q.Set(cache.WithObserver(load, nil), "x", nil, 0)
	})
	check(t, err)
	if len(events) != 3 || events[0].Hits != 0 || events[2].Kind != cache.Write || events[2].Affected != 0 || events[2].Failed {
		t.Fatal(events)
	}
}

func TestTypedMixedLocalEvents(t *testing.T) {
	t.Parallel()
	a, _ := sqliteStores(t)
	local := a.Local()
	check(t, local.Set(t.Context(), "bad", []byte("bad frame"), 0))
	check(t, cache.Typed[string](a, nil).Set(t.Context(), "valid", "value", 0))
	var events []cache.Event
	ctx := cache.WithObserver(t.Context(), func(_ context.Context, e cache.Event) { events = append(events, e) })
	v := cache.Typed[string](local, nil)
	_, err := v.GetMulti(ctx, "bad", "valid")
	check(t, err)
	_, _, err = v.Get(ctx, "bad")
	check(t, err)
	if len(events) != 2 || events[0].Hits != 1 || events[0].LocalHits != 0 || events[1].Hits != 0 || events[1].LocalHits != 0 {
		t.Fatal(events)
	}
}

func TestLoaderPanicEvent(t *testing.T) {
	t.Parallel()
	a, _ := sqliteStores(t)
	var events []cache.Event
	ctx := cache.WithObserver(t.Context(), func(_ context.Context, e cache.Event) { events = append(events, e) })
	func() {
		defer func() {
			if recover() != "loader" {
				t.Fatal("lost panic")
			}
		}()
		_, _ = a.Fetch(ctx, "x", cache.FetchOptions{}, func(context.Context) ([]byte, error) { panic("loader") })
	}()
	if len(events) != 2 || events[1].Kind != cache.Generate || !events[1].Failed {
		t.Fatal(events)
	}
}

func TestStaleLeaseWait(t *testing.T) {
	t.Parallel()
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cache.Migrations())
		p := cache.Store{DB: pg.Wrap(db)}
		exerciseWait(t, p.Local(), p.Local(), func() {
			_, err := db.Exec(t.Context(), "UPDATE grail_cache.entries SET expires_at=now()")
			check(t, err)
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		a, b := sqliteStores(t)
		exerciseWait(t, a.Local(), b.Local(), func() {
			_, err := a.DB.Exec(t.Context(), "UPDATE grail_cache_entries SET expires_at=?", time.Now().UnixMicro())
			check(t, err)
		})
	})
}

func exerciseWait(t *testing.T, writer, reader cache.Local, expire func()) {
	ctx := t.Context()
	check(t, writer.Set(ctx, "x", []byte("old"), time.Hour))
	writer.Reset()
	expire()
	var events []cache.Event
	waiter := cache.WithObserver(ctx, func(_ context.Context, e cache.Event) { events = append(events, e) })
	_, err := writer.Fetch(ctx, "x", cache.FetchOptions{}, func(context.Context) ([]byte, error) {
		got, err := reader.FetchMulti(waiter, []string{"x", "x"}, cache.FetchOptions{StaleFor: time.Minute}, func(context.Context, string) ([]byte, error) { return nil, errors.New("unexpected load") })
		check(t, err)
		if string(got["x"]) != "old" {
			t.Fatal(got)
		}
		return []byte("new"), nil
	})
	check(t, err)
	if len(events) != 2 || events[0].Kind != cache.ReadMulti || events[0].Hits != 0 {
		t.Fatal(events)
	}
	e := events[1]
	if e.Kind != cache.LeaseWait || e.During != cache.FetchMulti || e.Count != 1 || e.Polls != 1 || !e.Stale || e.Hits != 1 || e.Failed {
		t.Fatal(e)
	}
}

func TestFetchMultiLeaseLoss(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		checkMultiLease(t, cache.Store{DB: pg.Wrap(testdb.Postgres(t, cache.Migrations()))})
	})
	t.Run("sqlite", func(t *testing.T) {
		store, _ := sqliteStores(t)
		checkMultiLease(t, store)
	})
}

func checkMultiLease(t *testing.T, store interface {
	Get(context.Context, string) ([]byte, bool, error)
	Set(context.Context, string, []byte, time.Duration) error
	FetchMulti(context.Context, []string, cache.FetchOptions, func(context.Context, string) ([]byte, error)) (map[string][]byte, error)
}) {
	ctx := t.Context()
	check(t, store.Set(ctx, "hit", []byte("warm"), 0))
	var loads []string
	var writes []int64
	trace := cache.WithObserver(ctx, func(_ context.Context, e cache.Event) {
		if e.Kind == cache.Write && e.During == cache.FetchMulti {
			writes = append(writes, e.Affected)
		}
	})
	got, err := store.FetchMulti(trace, []string{"a", "hit", "a", "b"}, cache.FetchOptions{}, func(_ context.Context, key string) ([]byte, error) {
		loads = append(loads, key)
		if key == "a" {
			check(t, store.Set(ctx, key, []byte("winner"), 0))
		}
		return []byte(key), nil
	})
	check(t, err)
	if !slices.Equal(loads, []string{"a", "b"}) || !slices.Equal(writes, []int64{0, 1}) {
		t.Fatal(loads, writes)
	}
	if string(got["a"]) != "a" || string(got["hit"]) != "warm" || string(got["b"]) != "b" {
		t.Fatal(got)
	}
	for key, want := range map[string]string{"a": "winner", "b": "b"} {
		value, ok, err := store.Get(ctx, key)
		if err != nil || !ok || string(value) != want {
			t.Fatal(key, string(value), ok, err)
		}
	}
}
