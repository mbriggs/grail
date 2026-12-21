package cache_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestPostgresLocal(t *testing.T) {
	t.Parallel()
	store := cache.Store{DB: pg.Wrap(testdb.Postgres(t, cache.Migrations()))}
	exerciseLocal(t, store, store.Local)
}

func TestSQLiteLocal(t *testing.T) {
	t.Parallel()
	a, b := sqliteStores(t)
	exerciseLocal(t, a, b.Local)
}

func exerciseLocal(t *testing.T, base cache.Store, other func() cache.Local) {
	scope := base.Local
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	local := scope()
	expect := func(view cache.Local, key, want string) {
		t.Helper()
		v, hit, err := view.Get(ctx, key)
		if err != nil || !hit || v == nil || string(v) != want {
			t.Fatalf("%s: %q %v %v", key, v, hit, err)
		}
	}
	miss := func(view cache.Local, key string) {
		t.Helper()
		if hit, err := view.Exists(ctx, key); err != nil || hit {
			t.Fatal(key, hit, err)
		}
	}
	// A single-key miss is remembered. Bulk reads reconsider known misses.
	miss(local, "missing")
	check(t, other().Set(ctx, "missing", []byte("found"), 0))
	miss(local, "missing")
	values, err := local.GetMulti(ctx, "missing", "missing", "unknown")
	if err != nil || len(values) != 1 || string(values["missing"]) != "found" {
		t.Fatal(values, err)
	}
	check(t, other().Set(ctx, "missing", []byte("replaced"), 0))
	values["missing"][0] = '!'
	expect(local, "missing", "found")
	expect(scope(), "missing", "replaced")
	local.Reset()
	expect(local, "missing", "replaced")

	input := []byte("initial")
	check(t, local.Set(ctx, "k", input, 0))
	input[0] = '!'
	v, _, err := local.Get(ctx, "k")
	check(t, err)
	v[1] = '!'
	check(t, other().Set(ctx, "k", []byte("winner"), 0))
	expect(local, "k", "initial")
	expect(other(), "k", "winner")
	ok, err := local.SetIfAbsent(ctx, "k", []byte("loser"), 0)
	if ok || err != nil {
		t.Fatal(ok, err)
	}
	expect(local, "k", "winner")
	if n, incrementErr := base.Increment(ctx, "k", time.Hour); n != 1 || incrementErr != nil {
		t.Fatal(n, incrementErr)
	}
	expect(local, "k", "winner")

	check(t, local.SetVersions(ctx, map[string]cache.Versioned[[]byte]{
		"empty":  {Version: "", Value: []byte{}},
		"binary": {Version: "\x00", Value: []byte("binary")},
	}, 0))
	local.Reset()
	expect(local.WithVersion(""), "empty", "")
	miss(local.WithVersion("v2"), "empty")
	expect(local.WithVersion("\x00"), "binary", "binary")
	check(t, other().WithVersion("v2").Set(ctx, "binary", []byte("next"), time.Hour))
	expect(local.WithVersion("\x00"), "binary", "binary")
	values, err = local.GetVersions(ctx, map[string]string{"empty": "", "binary": "v2"})
	if err != nil || len(values) != 2 || values["empty"] == nil || string(values["binary"]) != "next" {
		t.Fatal(values, err)
	}
	miss(local.WithVersion("\x00"), "binary")
	expect(local, "binary", "next")

	check(t, local.SetMulti(ctx, map[string][]byte{"a": nil, "b": []byte("b")}, 0))
	if n, deleteMultiErr := other().DeleteMulti(ctx, "a", "b"); deleteMultiErr != nil || n != 2 {
		t.Fatal(n, deleteMultiErr)
	}
	values, err = local.GetMulti(ctx, "a", "b", "unknown")
	if err != nil || len(values) != 2 || values["a"] == nil || string(values["b"]) != "b" {
		t.Fatal(values, err)
	}
	_, err = local.DeleteMulti(ctx, "a", "b")
	check(t, err)
	miss(local, "a")
	miss(local, "b")

	// A lease loser returns its computed result but cannot warm the local view.
	got, err := local.Fetch(ctx, "late", cache.FetchOptions{}, func(ctx context.Context) ([]byte, error) {
		check(t, other().Set(ctx, "late", []byte("winner"), 0))
		return []byte("late"), nil
	})
	if err != nil || string(got) != "late" {
		t.Fatal(got, err)
	}
	expect(local, "late", "winner")
	var calls []string
	load := func(_ context.Context, k string) ([]byte, error) {
		calls = append(calls, k)
		return []byte(k), nil
	}
	values, err = local.FetchMulti(ctx, []string{"first", "late", "last", "first"}, cache.FetchOptions{}, load)
	if err != nil || len(values) != 3 || !slices.Equal(calls, []string{"first", "last"}) {
		t.Fatal(values, err, calls)
	}
	values["first"][0] = '!'
	if _, deleteErr := other().Delete(ctx, "first"); deleteErr != nil {
		t.Fatal(deleteErr)
	}
	expect(local, "first", "first")
	values, err = local.FetchVersions(ctx, map[string]string{"late": "forced"}, cache.FetchOptions{Force: true}, load)
	if err != nil || string(values["late"]) != "late" {
		t.Fatal(values, err)
	}
	expect(local.WithVersion("forced"), "late", "late")
	expect(other(), "late", "late")
	_, err = local.Fetch(ctx, "late", cache.FetchOptions{Force: true, SkipNil: true}, func(context.Context) ([]byte, error) { return nil, nil })
	check(t, err)
	expect(local, "late", "late")
	synctest.Test(t, func(t *testing.T) {
		// Replace one backend value and delete the other. Both local
		// copies must stay visible until their own deadlines.
		const ttl = time.Hour
		clockCtx := t.Context()
		view, writer := scope(), other()
		want := func(key, value string, hit bool) {
			t.Helper()
			v, ok, err := view.Get(clockCtx, key)
			if err != nil || ok != hit || string(v) != value {
				t.Fatalf("%s: %q hit=%v err=%v", key, v, ok, err)
			}
		}
		check(t, writer.Set(clockCtx, "loaded", []byte("old"), ttl))
		want("loaded", "old", true)
		check(t, view.Set(clockCtx, "written", nil, ttl))
		check(t, writer.Set(clockCtx, "loaded", []byte("new"), 0))
		if deleted, err := writer.Delete(clockCtx, "written"); err != nil || !deleted {
			t.Fatal(deleted, err)
		}
		time.Sleep(ttl / 2)
		want("loaded", "old", true)
		want("written", "", true)
		time.Sleep(ttl / 2)
		want("loaded", "new", true)
		want("written", "", false)
	})
	if _, err := local.Prune(ctx, cache.Limits{}, 100); err != nil {
		t.Fatal(err)
	}
	miss(local, "first")
	if ok, err := local.Delete(ctx, "k"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	miss(local, "k")
	if _, err := local.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	miss(local, "late")
	miss(other(), "late")
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, _, err := local.Get(canceled, "late"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestLocalConcurrent(t *testing.T) {
	t.Parallel()
	store, _ := sqliteStores(t)
	local := store.Local()
	ctx := t.Context()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			view := local.WithVersion(fmt.Sprint(i))
			if err := view.Set(ctx, "k", []byte(fmt.Sprint(i)), 0); err != nil {
				t.Error(err)
			}
			if v, ok, err := view.Get(ctx, "k"); err != nil || ok && string(v) != fmt.Sprint(i) {
				t.Error(v, ok, err)
			}
		})
	}
	wg.Wait()
	localValue, hit, err := local.Get(ctx, "k")
	check(t, err)
	shared, exists, err := store.Get(ctx, "k")
	if err != nil || !hit || !exists || string(localValue) != string(shared) {
		t.Fatal(localValue, shared, err)
	}
}

type observedQueries struct {
	pg.DB
	afterQuery func()
	calls      int
}

func (db *observedQueries) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	db.calls++
	tag, err := db.DB.Exec(ctx, query, args...)
	db.observed()
	return tag, err
}

func (db *observedQueries) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	db.calls++
	rows, err := db.DB.Query(ctx, query, args...)
	db.observed()
	return rows, err
}
func (db *observedQueries) observed() {
	if f := db.afterQuery; f != nil {
		db.afterQuery = nil
		f()
	}
}

func TestLocalRoundTrips(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := &observedQueries{DB: testdb.Postgres(t, cache.Migrations())}
	store := cache.Store{DB: pg.Wrap(db)}
	check(t, store.SetMulti(ctx, map[string][]byte{"a": []byte("old"), "b": nil, "c": nil}, 0))
	local := store.Local()
	db.calls = 0
	_, err := local.GetMulti(ctx, "a", "b")
	check(t, err)
	_, err = local.GetMulti(ctx, "b", "a", "c")
	check(t, err)
	_, err = local.FetchMulti(ctx, []string{"c", "a", "b"}, cache.FetchOptions{}, func(context.Context, string) ([]byte, error) {
		return nil, errors.New("unexpected load")
	})
	check(t, err)
	if db.calls != 2 {
		t.Fatal("expected two batch reads", db.calls)
	}
	for range 3 {
		if ok, existsErr := local.Exists(ctx, "absent"); existsErr != nil || ok {
			t.Fatal(ok, existsErr)
		}
	}
	if db.calls != 3 {
		t.Fatal("expected a single negative lookup", db.calls)
	}
	// While the first SELECT is outstanding, replace its result through the
	// same view on a second connection. The old row must not refill the view.
	local.Reset()
	db.afterQuery = func() { check(t, local.Set(ctx, "a", []byte("new"), 0)) }
	v, _, err := local.Get(ctx, "a")
	if string(v) != "old" || err != nil {
		t.Fatal(string(v), err)
	}
	v, _, err = local.Get(ctx, "a")
	if string(v) != "new" || err != nil || db.calls != 5 {
		t.Fatal(string(v), err, db.calls)
	}

	// A forced refresh can skip publication. The claim still invalidates
	// a read that started before the replacement on another connection.
	local.Reset()
	db.afterQuery = func() {
		check(t, store.Set(ctx, "a", []byte("replacement"), 0))
		_, err := local.Fetch(ctx, "a", cache.FetchOptions{Force: true, SkipNil: true},
			func(context.Context) ([]byte, error) { return nil, nil })
		check(t, err)
	}
	if v, _, err := local.Get(ctx, "a"); err != nil || string(v) != "new" {
		t.Fatal("overlapping read", string(v), err)
	}
	if v, _, err := local.Get(ctx, "a"); err != nil || string(v) != "replacement" {
		t.Fatal("stale value after forced refresh", string(v), err)
	}
}

// A read on a second connection sees the empty lease while the waiter
// inspects it. Once Fetch observes the publication, Get must see it too.
func TestLocalLeaseHandoff(t *testing.T) {
	t.Parallel()
	pool := testdb.Postgres(t, cache.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	remote := cache.Store{DB: pg.Wrap(pool)}
	db := &observedQueries{DB: pool}
	local := (cache.Store{DB: pg.Wrap(db)}).Local()
	const key = "label"
	miss := func() {
		if _, hit, err := local.Get(ctx, key); err != nil || hit {
			t.Fatal("expected unfilled lease", hit, err)
		}
	}
	_, err := remote.Fetch(ctx, key, cache.FetchOptions{}, func(ctx context.Context) ([]byte, error) {
		miss()
		interleaved := false
		db.afterQuery = func() { // unsuccessful claim
			db.afterQuery = func() { // first inspection still sees the empty lease
				miss()
				check(t, remote.Set(ctx, key, []byte("winner"), 0))
				interleaved = true
			}
		}
		got, err := local.Fetch(ctx, key, cache.FetchOptions{}, func(context.Context) ([]byte, error) {
			return nil, errors.New("unexpected loader")
		})
		if err != nil || !interleaved || string(got) != "winner" {
			t.Fatal("handoff", interleaved, string(got), err)
		}
		if v, hit, err := local.Get(ctx, key); err != nil || !hit || string(v) != "winner" {
			t.Fatal("stale local miss after successful fetch", string(v), hit, err)
		}
		return []byte("late"), nil
	})
	check(t, err)
}
