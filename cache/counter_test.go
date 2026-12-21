package cache_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/web"
)

type counters interface {
	ReadCounter(context.Context, string) (int64, bool, error)
	WriteCounter(context.Context, string, int64, time.Duration) error
	WriteCounterIfAbsent(context.Context, string, int64, time.Duration) (bool, error)
	DeleteCounter(context.Context, string) (bool, error)
	Add(context.Context, string, int64, time.Duration) (int64, error)
	Increment(context.Context, string, time.Duration) (int64, error)
	Decrement(context.Context, string, time.Duration) (int64, error)
}

func counterStores(t *testing.T, run func(*testing.T, counters, counters)) {
	t.Helper()
	t.Run("memory", func(t *testing.T) { m := memory.NewCounters(1 << 20); run(t, m, m) })
	t.Run("sqlite", func(t *testing.T) { a, b := sqliteStores(t); run(t, a, b.WithVersion("rev")) })
	t.Run("postgres", func(t *testing.T) {
		c := cache.Store{DB: pg.Wrap(testdb.Postgres(t, cache.Migrations()))}
		run(t, c.WithVersion("v1"), c.WithVersion("v2"))
	})
	t.Run("sharded", func(t *testing.T) {
		a, _ := sqliteStores(t)
		b, _ := sqliteStores(t)
		s, err := cache.NewSharded(map[string]cache.Store{"one": a, "two": b})
		check(t, err)
		run(t, s, s.WithVersion("rev"))
	})
}

// Admission and administration must share one counter across handles.
func TestSharedRateLimit(t *testing.T) {
	t.Parallel()
	counterStores(t, func(t *testing.T, a, b counters) {
		ctx := t.Context()
		limit := web.RateLimit{Scope: "verification", Max: 3, Within: time.Minute}
		const subject = "member"
		key := limit.CounterKey(subject)
		var passed atomic.Int64
		var group sync.WaitGroup
		start := make(chan struct{})
		for i := range 12 {
			store := []counters{a, b}[i%2]
			group.Go(func() {
				<-start
				if ok, err := limit.Allow(ctx, store, subject); err != nil {
					t.Error(err)
				} else if ok {
					passed.Add(1)
				}
			})
		}
		close(start)
		group.Wait()
		if passed.Load() != limit.Max {
			t.Fatalf("admitted %d of 12, want %d", passed.Load(), limit.Max)
		}
		if n, found, err := b.ReadCounter(ctx, key); err != nil || !found || n != 12 {
			t.Fatal(n, found, err)
		}
		check(t, b.WriteCounter(ctx, key, limit.Max, limit.Within))
		if ok, err := limit.Allow(ctx, a, subject); err != nil || ok {
			t.Fatal(ok, err)
		}
		if removed, err := b.DeleteCounter(ctx, key); err != nil || !removed {
			t.Fatal(removed, err)
		}
		if ok, err := limit.Allow(ctx, a, subject); err != nil || !ok {
			t.Fatal(ok, err)
		}
	})
}

func TestCounterLifecycle(t *testing.T) {
	t.Parallel()
	counterStores(t, func(t *testing.T, a, b counters) {
		ctx := t.Context()
		key := strings.Repeat("k\x00", 1025)
		expect := func(n int64, hit bool) {
			t.Helper()
			if got, ok, err := a.ReadCounter(ctx, key); err != nil || got != n || ok != hit {
				t.Fatal(got, ok, err, n, hit)
			}
		}
		expect(0, false)
		if ok, err := b.DeleteCounter(ctx, key); err != nil || ok {
			t.Fatal(ok, err)
		}
		check(t, b.WriteCounter(ctx, key, 0, 0))
		expect(0, true)
		if ok, err := a.WriteCounterIfAbsent(ctx, key, 4, time.Second); err != nil || ok {
			t.Fatal(ok, err)
		}
		if n, err := b.Add(ctx, key, -4, time.Microsecond); err != nil || n != -4 {
			t.Fatal(n, err)
		}
		time.Sleep(time.Millisecond)
		expect(-4, true)
		check(t, b.WriteCounter(ctx, key, 8, time.Microsecond))
		time.Sleep(time.Millisecond)
		expect(0, false)
		var winners atomic.Int32
		var wg sync.WaitGroup
		for i := range 24 {
			c := []counters{a, b}[i%2]
			wg.Go(func() {
				if wrote, err := c.WriteCounterIfAbsent(ctx, key, -1, time.Hour); err != nil {
					t.Error(err)
				} else if wrote {
					winners.Add(1)
				}
				if _, err := c.Increment(ctx, key, 0); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if winners.Load() != 1 {
			t.Fatal(winners.Load())
		}
		expect(23, true)
		for _, invalid := range []time.Duration{-1, time.Nanosecond} {
			if err := b.WriteCounter(ctx, key, 0, invalid); err == nil {
				t.Fatal("invalid TTL accepted")
			}
		}
		expect(23, true)
		check(t, a.WriteCounter(ctx, key, math.MaxInt64, 0))
		if _, err := b.Increment(ctx, key, 0); err == nil {
			t.Fatal("overflow succeeded")
		}
		expect(math.MaxInt64, true)
		check(t, a.WriteCounter(ctx, key, math.MinInt64, 0))
		if _, err := b.Decrement(ctx, key, 0); err == nil {
			t.Fatal("underflow succeeded")
		}
		expect(math.MinInt64, true)
		if ok, err := b.DeleteCounter(ctx, key); !ok || err != nil {
			t.Fatal(ok, err)
		}
		expect(0, false)
	})
}

func TestCounterEvents(t *testing.T) {
	t.Parallel()
	counterStores(t, func(t *testing.T, a, b counters) {
		var got []cache.Event
		ctx := cache.WithObserver(t.Context(), func(_ context.Context, e cache.Event) { got = append(got, e) })
		check(t, a.WriteCounter(ctx, "a", 1, 0))
		_, err := a.WriteCounterIfAbsent(ctx, "a", 2, 0)
		check(t, err)
		_, err = b.Decrement(ctx, "a", 0)
		check(t, err)
		_, _, err = a.ReadCounter(ctx, "a")
		check(t, err)
		_, err = a.DeleteCounter(ctx, "a")
		check(t, err)
		if err := b.WriteCounter(ctx, "a", 0, -1); err == nil {
			t.Fatal("expected failure")
		}
		want := []cache.Event{
			{Kind: cache.Write, Count: 1, Affected: 1},
			{Kind: cache.Write, Count: 1},
			{Kind: cache.Decrement, Count: 1, Affected: 1},
			{Kind: cache.Read, Count: 1, Hits: 1},
			{Kind: cache.Delete, Count: 1, Affected: 1},
			{Kind: cache.Write, Count: 1, Failed: true},
		}
		if len(got) != len(want) {
			t.Fatal(got)
		}
		for i, e := range got {
			e.Duration = 0
			if e != want[i] {
				t.Fatalf("event %d: %+v, want %+v", i, e, want[i])
			}
		}
	})
}

func TestLiveRailsCounters(t *testing.T) {
	t.Parallel()
	lib := testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	out, err := testcases.Ruby(t.Context(), "-I"+lib, "-e", `
require "active_support"
require "active_support/cache"
require "active_support/cache/memory_store"
require "json"
c=ActiveSupport::Cache::MemoryStore.new
key="runs"
results=[c.read_counter(key)]
c.write_counter(key,0)
results << c.read_counter(key) << c.increment(key,4) << c.decrement(key,9) << c.read_counter(key)
c.write_counter(key,8,unless_exist:true)
results << c.read_counter(key)
c.delete(key)
results << c.read_counter(key) << c.decrement(key,7)
puts JSON.generate(results)
`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	counterStores(t, func(t *testing.T, a, b counters) {
		ctx := t.Context()
		const key = "runs"
		read := func() any {
			n, ok, err := a.ReadCounter(ctx, key)
			check(t, err)
			if !ok {
				return nil
			}
			return n
		}
		add := func(n int64) int64 { value, err := b.Add(ctx, key, n, 0); check(t, err); return value }
		results := []any{read()}
		check(t, b.WriteCounter(ctx, key, 0, 0))
		results = append(results, read(), add(4), add(-9), read())
		_, err := b.WriteCounterIfAbsent(ctx, key, 8, 0)
		check(t, err)
		results = append(results, read())
		_, err = b.DeleteCounter(ctx, key)
		check(t, err)
		results = append(results, read(), add(-7))
		got, err := json.Marshal(results)
		check(t, err)
		if !bytes.Equal(bytes.TrimSpace(out), got) {
			t.Fatalf("Rails %sGrail %s", out, got)
		}
	})
}

func TestSolidCacheCounterExpiry(t *testing.T) {
	t.Parallel()
	root, lib := testcases.Reference(t, "GRAIL_SOLID_CACHE_ROOT"), testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	out, err := testcases.Ruby(t.Context(), "-I"+lib, "-I"+filepath.Join(root, "lib"), "-e", `
require "active_support"
require "active_support/cache"
require "solid_cache/store/api"
store=Class.new(ActiveSupport::Cache::Store){ include SolidCache::Store::Api }.new
entry=ActiveSupport::Cache::Entry.new(3, expires_in: 60)
raw=store.send(:serialize_entry,entry)
adjusted=store.send(:adjusted_entry,raw,2,expires_in: 3600)
puts [adjusted.value,adjusted.expires_at==entry.expires_at].join(" ")
`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	c, _ := sqliteStores(t)
	ctx := t.Context()
	check(t, c.WriteCounter(ctx, "runs", 3, time.Minute))
	expiry := func() int64 {
		var n int64
		check(t, cachePool(t, c).QueryRowContext(ctx, "SELECT expires_at FROM grail_cache_counters").Scan(&n))
		return n
	}
	before := expiry()
	n, err := c.Add(ctx, "runs", 2, time.Hour)
	check(t, err)
	got := fmt.Sprint(n, " ", expiry() == before)
	if got != strings.TrimSpace(string(out)) {
		t.Fatalf("Solid Cache %sGrail %s", out, got)
	}

}

func TestMemoryCounterBudget(t *testing.T) {
	t.Parallel()
	m := memory.NewCounters(500)
	ctx := t.Context()
	for _, key := range []string{"a", "b", "c"} {
		check(t, m.WriteCounter(ctx, key, 0, 0))
	}
	if _, ok, err := m.ReadCounter(ctx, "a"); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := m.WriteCounter(ctx, strings.Repeat("a", 500), 1, 0); err == nil {
		t.Fatal("oversized counter accepted")
	}
	if _, ok, err := m.ReadCounter(ctx, "c"); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
