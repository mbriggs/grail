package cache_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func sqliteStores(t *testing.T) (cache.Store, cache.Store) {
	t.Helper()
	return sqlitePair(t, "_pragma=busy_timeout(5000)")
}

func sqlitePair(t *testing.T, options string) (cache.Store, cache.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cache.sqlite")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cache.SQLiteMigrations()}}
	check(t, r.Migrate(t.Context()))
	t.Cleanup(func() { check(t, r.Rollback(context.Background(), 1)) })
	open := func() cache.Store {
		db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&"+options)
		check(t, err)
		t.Cleanup(func() { check(t, db.Close()) })
		db.SetMaxOpenConns(1)
		check(t, db.PingContext(t.Context()))
		return cache.Store{DB: sqlite.Wrap(db)}
	}
	return open(), open()
}

func TestSQLiteBatchReadDuringWrite(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	writer, reader := sqlitePair(t, "_txlock=immediate&_pragma=busy_timeout(0)")
	check(t, writer.WithVersion("v1").SetMulti(ctx, map[string][]byte{"a": []byte("one"), "b": []byte("two")}, 0))
	tx, err := cachePool(t, writer).BeginTx(ctx, nil)
	check(t, err)
	defer testcases.Rollback(t, tx)
	_, err = tx.ExecContext(ctx, "DELETE FROM grail_cache_entries")
	check(t, err)
	hits, err := reader.GetMulti(ctx, "a", "b")
	if err != nil || string(hits["a"]) != "one" || string(hits["b"]) != "two" {
		t.Fatal(hits, err)
	}
	hits, err = reader.GetVersions(ctx, map[string]string{"a": "v1", "b": "v2"})
	if err != nil || len(hits) != 1 || string(hits["a"]) != "one" {
		t.Fatal(hits, err)
	}
	check(t, tx.Commit())
	hits, err = reader.GetMulti(ctx, "a", "b")
	if err != nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
}

func TestSQLiteBatches(t *testing.T) {
	t.Parallel()
	a, b := sqliteStores(t)
	ctx := t.Context()
	data := map[string]cache.Versioned[[]byte]{}
	versions := map[string]string{}
	var keys []string
	for i := range 1100 {
		k := fmt.Sprint(i)
		if i == 0 {
			k = strings.Repeat("x", 2048)
		}
		keys = append(keys, k)
		data[k] = cache.Versioned[[]byte]{Version: "a\x00", Value: []byte(k)}
		versions[k] = "a\x00"
	}
	check(t, a.SetVersions(ctx, data, 0))
	hits, err := b.GetVersions(ctx, versions)
	check(t, err)
	if len(hits) != len(keys) || string(hits[keys[0]]) != keys[0] {
		t.Fatal(len(hits))
	}
	n, err := b.DeleteMulti(ctx, append(keys, keys[0])...)
	if n != 1100 || err != nil {
		t.Fatal(n, err)
	}
	_, err = a.DB.Exec(ctx, `CREATE TRIGGER reject_second BEFORE INSERT ON grail_cache_entries
 WHEN EXISTS(SELECT 1 FROM grail_cache_entries) BEGIN SELECT RAISE(ABORT,'second'); END`)
	check(t, err)
	if setMultiErr := a.SetMulti(ctx, map[string][]byte{"a": nil, "b": nil}, 0); setMultiErr == nil {
		t.Fatal("expected failed batch")
	}
	if n, clearErr := b.Clear(ctx); clearErr != nil || n != 0 {
		t.Fatal(n, clearErr)
	}
	_, err = a.DB.Exec(ctx, "DROP TRIGGER reject_second")
	check(t, err)
	check(t, a.WithVersion("").Set(ctx, "empty", nil, 0))
	if ok, existsErr := b.WithVersion("other").Exists(ctx, "empty"); ok || existsErr != nil {
		t.Fatal(ok, existsErr)
	}
	if ok, setIfAbsentErr := b.SetIfAbsent(ctx, "empty", []byte("x"), 0); ok || setIfAbsentErr != nil {
		t.Fatal(ok, setIfAbsentErr)
	}
	check(t, a.SetMulti(ctx, map[string][]byte{"legacy": nil, "more": {}}, 0))
	hits, err = b.WithVersion("other").GetMulti(ctx, "legacy", "empty", "more")
	if err != nil || len(hits) != 2 || hits["legacy"] == nil || hits["more"] == nil {
		t.Fatal(hits, err)
	}
	if v, ok, err := b.Get(ctx, "empty"); err != nil || !ok || v == nil || len(v) != 0 {
		t.Fatal(v, ok, err)
	}
}

func TestSQLiteConcurrent(t *testing.T) {
	t.Parallel()
	a, b := sqliteStores(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var calls, winners atomic.Int32
	var wg sync.WaitGroup
	for i := range 32 {
		c := []cache.Store{a, b}[i%2]
		wg.Go(func() {
			v, err := c.Fetch(ctx, "k", cache.FetchOptions{}, func(context.Context) ([]byte, error) {
				calls.Add(1)
				return []byte("cached"), nil
			})
			if err != nil || string(v) != "cached" {
				t.Error(v, err)
			}
			if ok, err := c.SetIfAbsent(ctx, "once", nil, 0); err != nil {
				t.Error(err)
			} else if ok {
				winners.Add(1)
			}
			if _, err := c.Increment(ctx, "k", time.Hour); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 || winners.Load() != 1 {
		t.Fatal(calls.Load(), winners.Load())
	}
	if n, err := a.Clear(ctx); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := b.Decrement(ctx, "k", time.Second); n != 31 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := a.Add(ctx, "k", math.MaxInt64, time.Hour); err == nil {
		t.Fatal("overflow")
	}
	if n, found, err := a.ReadCounter(ctx, "k"); err != nil || !found || n != 31 {
		t.Fatal(n, err)
	}
	var until int64
	check(t, cachePool(t, a).QueryRowContext(t.Context(), "SELECT expires_at FROM grail_cache_counters").Scan(&until))
	if until < time.Now().Add(30*time.Minute).UnixMicro() {
		t.Fatal("window changed")
	}
	_, err := b.DB.Exec(t.Context(), "UPDATE grail_cache_counters SET expires_at=0")
	check(t, err)
	if n, err := a.Decrement(ctx, "k", time.Hour); err != nil || n != -1 {
		t.Fatal(n, err)
	}
	b.Namespace = "other"
	if n, err := b.Increment(ctx, "k", time.Hour); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestSQLiteRefresh(t *testing.T) {
	t.Parallel()
	a, b := sqliteStores(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	old, newer := a.WithVersion("v1"), b.WithVersion("v2")
	check(t, old.Set(ctx, "k", []byte("old"), 0))
	_, err := a.DB.Exec(t.Context(), "UPDATE grail_cache_entries SET expires_at=?", time.Now().UnixMicro())
	check(t, err)
	opts := cache.FetchOptions{StaleFor: time.Minute}
	fail := errors.New("unexpected load")
	noLoad := func(context.Context) ([]byte, error) { return nil, fail }
	v, err := newer.Fetch(ctx, "k", opts, func(ctx context.Context) ([]byte, error) {
		if stale, fetchErr := old.Fetch(ctx, "k", opts, noLoad); fetchErr != nil || string(stale) != "old" {
			t.Fatal(string(stale), fetchErr)
		}
		short, stop := context.WithTimeout(ctx, 40*time.Millisecond)
		defer stop()
		if _, fetchErr := newer.Fetch(short, "k", opts, noLoad); !errors.Is(fetchErr, context.DeadlineExceeded) {
			t.Fatal(fetchErr)
		}
		if n, pruneErr := a.Prune(ctx, cache.Limits{}, 10); pruneErr != nil || n != 0 {
			t.Fatal(n, pruneErr)
		}
		_, execErr := a.DB.Exec(ctx, "UPDATE grail_cache_entries SET refresh_until=0")
		check(t, execErr)
		_, fetchErr := old.Fetch(ctx, "k", opts, func(context.Context) ([]byte, error) { return []byte("winner"), nil })
		check(t, fetchErr)
		return []byte("late"), nil
	})
	if err != nil || string(v) != "late" {
		t.Fatal(string(v), err)
	}
	if got, fetchErr := old.Fetch(ctx, "k", opts, noLoad); fetchErr != nil || string(got) != "winner" {
		t.Fatal(string(got), fetchErr)
	}
	if _, fetchErr := newer.Fetch(ctx, "k", opts, noLoad); !errors.Is(fetchErr, fail) {
		t.Fatal(fetchErr)
	}
	if got, fetchErr := old.Fetch(ctx, "k", opts, noLoad); fetchErr != nil || string(got) != "winner" {
		t.Fatal(string(got), fetchErr)
	}
	var calls int
	load := func(ctx context.Context, key string) ([]byte, error) { calls++; return nil, nil }
	hits, err := b.FetchVersions(ctx, map[string]string{"k": "v1", "missing": "v"}, cache.FetchOptions{SkipNil: true}, load)
	if err != nil || len(hits) != 2 || calls != 1 {
		t.Fatal(hits, calls, err)
	}
	hits, err = a.FetchMulti(ctx, []string{"k", "k", "missing"}, cache.FetchOptions{Force: true}, load)
	if err != nil || len(hits) != 2 || calls != 3 {
		t.Fatal(hits, calls, err)
	}
	// Empty blobs remain hits even when read through the waiter path.
	_, err = a.DB.Exec(t.Context(), "UPDATE grail_cache_entries SET expires_at=?", time.Now().UnixMicro())
	check(t, err)
	_, err = a.Fetch(ctx, "k", opts, func(ctx context.Context) ([]byte, error) {
		stale, fetchErr := b.Fetch(ctx, "k", opts, noLoad)
		if fetchErr != nil || stale == nil || len(stale) != 0 {
			t.Fatal(stale, fetchErr)
		}
		return nil, nil
	})
	check(t, err)
	canceled, stop := context.WithCancel(ctx)
	_, err = a.Fetch(canceled, "cancel", opts, func(context.Context) ([]byte, error) { stop(); return []byte("late"), nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if n, err := a.Clear(ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestSQLiteEviction(t *testing.T) {
	t.Parallel()
	a, b := sqliteStores(t)
	ctx := t.Context()
	b.Namespace = "other"
	check(t, b.Set(ctx, "x", nil, 0))
	for _, k := range []string{"a", "b", "c"} {
		check(t, a.WithVersion("v").Set(ctx, k, []byte("1"), 0))
	}
	if n, err := a.Prune(ctx, cache.Limits{MaxEntries: 1}, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if ok, err := a.Exists(ctx, "a"); err != nil || ok {
		t.Fatal(ok, err)
	}
	if n, err := a.Prune(ctx, cache.Limits{MaxBytes: 7}, 10); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if ok, err := a.Exists(ctx, "c"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	_, err := a.DB.Exec(t.Context(), "UPDATE grail_cache_entries SET created_at=0")
	check(t, err)
	if n, err := a.Prune(ctx, cache.Limits{MaxAge: time.Hour}, 10); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if ok, err := b.Exists(ctx, "x"); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestMaintainSQLite(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store, other := sqliteStores(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		set := func(k string) { check(t, store.Set(ctx, k, []byte(k), 0)) }
		expect := func(k string, want bool) {
			t.Helper()
			if v, ok, err := other.Get(ctx, k); err != nil || ok != want || (ok && string(v) != k) {
				t.Fatal(k, v, ok, err)
			}
		}
		set("first")
		set("second")
		done := make(chan error, 1)
		sweep := cache.Maintenance{Limits: cache.Limits{MaxEntries: 1}, Batch: 1, Interval: time.Hour}
		go func() { done <- sweep.Run(ctx, store.Prune) }()
		synctest.Wait()
		expect("first", false)
		set("third")
		set("second")
		time.Sleep(time.Hour - time.Second)
		synctest.Wait()
		expect("second", true)
		time.Sleep(time.Second)
		synctest.Wait()
		expect("second", false)
		expect("third", true)
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func cachePool(t testing.TB, store cache.Store) *sql.DB {
	t.Helper()
	pool, err := sqlite.UnwrapPool(store.DB)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestStoreTransaction(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, _ := sqliteStores(t)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("discard this transaction")
	err := store.DB.Transaction(ctx, func(tx record.Tx) error {
		scoped := cache.Store{DB: tx}
		if err := scoped.SetMulti(ctx, map[string][]byte{"a": []byte("new"), "b": nil}, 0); err != nil {
			return err
		}
		hits, err := scoped.GetMulti(ctx, "a", "b")
		if err != nil || len(hits) != 2 || string(hits["a"]) != "new" {
			t.Fatal(hits, err)
		}
		_, err = scoped.Fetch(ctx, "missing", cache.FetchOptions{}, func(context.Context) ([]byte, error) {
			t.Fatal("ran a refresh loader inside a transaction")
			return nil, nil
		})
		if err == nil {
			t.Fatal("refresh accepted a transaction")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if ok, err := store.Exists(ctx, "a"); err != nil || ok {
		t.Fatal(ok, err)
	}
}
