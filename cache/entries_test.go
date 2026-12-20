package cache_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestEntries(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx := t.Context()
	c := cache.Postgres{DB: db}
	other := cache.Postgres{DB: db, Namespace: "other"}
	long := strings.Repeat("abc", 1000)
	values := map[string][]byte{"": nil, "k": {0, 1, 255}, long: {1}, long + "!": {2}, "a\x00b": {}}
	check(t, c.SetMulti(ctx, values, time.Hour))
	check(t, other.Set(ctx, "k", []byte("other"), 0))
	hits, err := c.GetMulti(ctx, "", "k", "k", long, long+"!", "a\x00b", "missing")
	check(t, err)
	if len(hits) != len(values) {
		t.Fatal(len(hits))
	}
	for key, want := range values {
		v, hit, getErr := c.Get(ctx, key)
		if getErr != nil || !hit || !bytes.Equal(v, want) || !bytes.Equal(hits[key], want) {
			t.Fatal(key, v, hit, getErr)
		}
	}
	if ok, setIfAbsentErr := c.SetIfAbsent(ctx, "k", nil, 0); setIfAbsentErr != nil || ok {
		t.Fatal(ok, setIfAbsentErr)
	}
	_, err = db.Exec(ctx, "UPDATE grail_cache.entries SET expires_at=now() WHERE namespace=''")
	check(t, err)
	if ok, existsErr := c.Exists(ctx, "k"); existsErr != nil || ok {
		t.Fatal(ok, existsErr)
	}
	if ok, setIfAbsentErr := c.SetIfAbsent(ctx, "k", nil, 0); setIfAbsentErr != nil || !ok {
		t.Fatal(ok, setIfAbsentErr)
	}
	if n, deleteMultiErr := c.DeleteMulti(ctx, long, long, "missing"); deleteMultiErr != nil || n != 1 {
		t.Fatal(n, deleteMultiErr)
	}
	if n, clearErr := c.Clear(ctx); clearErr != nil || n != 4 {
		t.Fatal(n, clearErr)
	}
	if got, ok, getErr := other.Get(ctx, "k"); getErr != nil || !ok || string(got) != "other" {
		t.Fatal(got, ok, getErr)
	}
	tx, err := db.Begin(ctx)
	check(t, err)
	check(t, (cache.Postgres{DB: tx}).Set(ctx, "k", nil, 0))
	check(t, tx.Rollback(ctx))
	if ok, err := c.Exists(ctx, "k"); err != nil || ok {
		t.Fatal(ok, err)
	}
}

func TestFetch(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c := cache.Postgres{DB: db}
	opts := cache.FetchOptions{TTL: time.Hour}
	var calls atomic.Int32
	load := func(context.Context) ([]byte, error) { calls.Add(1); return []byte("first"), nil }
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			data, err := c.Fetch(ctx, "k", opts, load)
			if err != nil || string(data) != "first" {
				t.Error(data, err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	_, err := db.Exec(ctx, "UPDATE grail_cache.entries SET expires_at=now()")
	check(t, err)
	// Interleave another caller while the loader owns the lease.
	got, err := c.Fetch(ctx, "k", opts, func(ctx context.Context) ([]byte, error) {
		stale, fetchErr := c.Fetch(ctx, "k", cache.FetchOptions{StaleFor: time.Minute}, load)
		if fetchErr != nil || string(stale) != "first" {
			t.Fatal(stale, fetchErr)
		}
		timeout, stop := context.WithTimeout(ctx, 30*time.Millisecond)
		defer stop()
		if _, opErr := c.Fetch(timeout, "k", opts, load); !errors.Is(opErr, context.DeadlineExceeded) {
			t.Fatal(opErr)
		}
		if n, pruneErr := c.Prune(ctx, cache.Limits{}, 10); pruneErr != nil || n != 0 {
			t.Fatal(n, pruneErr)
		}
		check(t, c.Set(ctx, "k", []byte("newer"), 0))
		return []byte("superseded"), nil
	})
	if err != nil || string(got) != "superseded" {
		t.Fatal(got, err)
	}
	if v, _, getErr := c.Get(ctx, "k"); getErr != nil || string(v) != "newer" {
		t.Fatal(v, getErr)
	}
	_, err = c.Delete(ctx, "k")
	check(t, err)
	failure := errors.New("load")
	_, err = c.Fetch(ctx, "k", opts, func(context.Context) ([]byte, error) { return nil, failure })
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	_, err = c.Fetch(ctx, "k", opts, load)
	check(t, err)
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx := t.Context()
	c := cache.Postgres{DB: db}
	for i := range 6 {
		check(t, c.Set(ctx, fmt.Sprint(i), []byte("xx"), 0))
	}
	prune := func(l cache.Limits, batch int, want int64) {
		t.Helper()
		n, err := c.Prune(ctx, l, batch)
		if err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	prune(cache.Limits{MaxEntries: 3}, 2, 2)
	prune(cache.Limits{MaxBytes: 8}, 10, 2)
	hits, err := c.GetMulti(ctx, "0", "1", "2", "3", "4", "5")
	if err != nil || len(hits) != 2 || hits["4"] == nil || hits["5"] == nil {
		t.Fatal(hits, err)
	}
	_, err = db.Exec(ctx, "UPDATE grail_cache.entries SET created_at=now()-interval '1 day'")
	check(t, err)
	// A second session can pass a locked FIFO head. Roll back the first
	// sweep to prove that each session deleted a different age victim.
	limits := cache.Limits{MaxAge: time.Hour}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	if n, pruneErr := (cache.Postgres{DB: tx}).Prune(ctx, limits, 1); pruneErr != nil || n != 1 {
		t.Fatal(n, pruneErr)
	}
	prune(limits, 10, 1)
	check(t, tx.Rollback(ctx))
	if _, ok, getErr := c.Get(ctx, "4"); getErr != nil || !ok {
		t.Fatal(ok, getErr)
	}
	prune(limits, 10, 1)
	check(t, c.Set(ctx, "lock", nil, 0))
	_, err = db.Exec(ctx, "UPDATE grail_cache.entries SET expires_at=now()")
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT FROM grail_cache.entries FOR UPDATE"); err != nil {
			return err
		}
		prune(cache.Limits{}, 10, 0)
		return nil
	}))
	prune(cache.Limits{}, 1, 1)
}

func TestLeaseRecovery(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c := cache.Postgres{DB: db}
	opts := cache.FetchOptions{TTL: time.Hour}
	_, err := c.Fetch(ctx, "key", opts, func(ctx context.Context) ([]byte, error) {
		_, err := db.Exec(ctx, "UPDATE grail_cache.entries SET refresh_until=now()")
		check(t, err)
		_, err = c.Fetch(ctx, "key", opts, func(context.Context) ([]byte, error) { return []byte("recovered"), nil })
		check(t, err)
		return []byte("late"), nil
	})
	check(t, err)
	if v, ok, getErr := c.Get(ctx, "key"); getErr != nil || !ok || string(v) != "recovered" {
		t.Fatal(v, ok, getErr)
	}
	_, err = c.Fetch(ctx, "deleted", opts, func(ctx context.Context) ([]byte, error) {
		_, deleteErr := c.Delete(ctx, "deleted")
		check(t, deleteErr)
		return []byte("late"), nil
	})
	check(t, err)
	if ok, existsErr := c.Exists(ctx, "deleted"); existsErr != nil || ok {
		t.Fatal(ok, existsErr)
	}
	func() {
		defer func() {
			if recover() != "boom" {
				t.Fatal("panic lost")
			}
		}()
		_, _ = c.Fetch(ctx, "panic", opts, func(context.Context) ([]byte, error) { panic("boom") })
	}()
	_, err = c.Fetch(ctx, "panic", opts, func(context.Context) ([]byte, error) { return nil, nil })
	check(t, err)
	if data, hit, err := c.Get(ctx, "panic"); err != nil || !hit || len(data) != 0 {
		t.Fatal(data, hit, err)
	}
}

func TestCounterNamespaces(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx := t.Context()
	c := cache.Postgres{DB: db}
	other := cache.Postgres{DB: db, Namespace: "other"}
	if n, err := c.Add(ctx, "other\x00key", 5, time.Hour); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	if n, err := other.Decrement(ctx, "key", time.Hour); err != nil || n != -1 {
		t.Fatal(n, err)
	}
	if _, err := other.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := other.Increment(ctx, "key", time.Hour); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
