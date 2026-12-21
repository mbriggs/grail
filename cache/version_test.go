package cache_test

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record/pg"
)

func TestMemoryVersions(t *testing.T) {
	t.Parallel()
	base := memory.New[string](248)
	one, two := base.WithVersion(""), base.WithVersion("two")
	if !one.Set("k", "first", 0) {
		t.Fatal("no space")
	}
	if _, ok := two.Get("k"); ok {
		t.Fatal("empty version treated as absent")
	}
	if got, ok := base.Get("k"); !ok || got != "first" {
		t.Fatal(got)
	}
	if !two.Set("k", "next", 0) {
		t.Fatal("replacement")
	}
	if _, ok := one.Get("k"); ok {
		t.Fatal("old revision survived")
	}
	if two.Set("k", "large", 0) || base.Delete("k") {
		t.Fatal("version bytes not counted")
	}
	if !base.Set("k", "legacy", 0) {
		t.Fatal("unversioned write")
	}
	if v, ok := two.Get("k"); !ok || v != "legacy" {
		t.Fatal(v)
	}
	one.Clear()
	if _, ok := base.Get("k"); ok {
		t.Fatal("clear private to view")
	}
}

func TestVersionedEntries(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx := t.Context()
	base := cache.Store{DB: pg.Wrap(db)}
	one, two := base.WithVersion(""), base.WithVersion("two\x00")
	check(t, one.Set(ctx, "a", []byte("v1"), 0))
	if _, hit, err := two.Get(ctx, "a"); err != nil || hit {
		t.Fatal(hit, err)
	}
	if hit, err := two.Exists(ctx, "a"); err != nil || hit {
		t.Fatal(hit, err)
	}
	if written, err := two.SetIfAbsent(ctx, "a", []byte("new"), 0); err != nil || written {
		t.Fatal(written, err)
	}
	if v, hit, err := base.Get(ctx, "a"); err != nil || !hit || string(v) != "v1" {
		t.Fatal(string(v), hit, err)
	}
	check(t, base.Set(ctx, "b", nil, 0))
	hits, err := two.GetMulti(ctx, "a", "b")
	check(t, err)
	if len(hits) != 1 || hits["b"] == nil {
		t.Fatal(hits)
	}
	key := strings.Repeat("x", 2048)
	check(t, two.SetVersions(ctx, map[string]cache.Versioned[[]byte]{"a": {Version: "two\x00", Value: []byte("fresh")}, key: {Version: "other", Value: []byte("long")}}, time.Hour))
	hits, err = base.GetVersions(ctx, map[string]string{"a": "", "b": "any", key: "other"})
	check(t, err)
	if len(hits) != 2 || hits["b"] == nil || string(hits[key]) != "long" {
		t.Fatal(hits)
	}
	if ok, existsErr := two.Exists(ctx, "a"); !ok || existsErr != nil {
		t.Fatal(ok, existsErr)
	}
	if deleted, deleteErr := one.Delete(ctx, "a"); !deleted || deleteErr != nil {
		t.Fatal(deleted, deleteErr)
	}
	_, err = base.Clear(ctx)
	check(t, err)
	check(t, two.Set(ctx, "x", []byte("x"), 0))
	if n, err := base.Prune(ctx, cache.Limits{MaxBytes: 4}, 10); n != 1 || err != nil {
		t.Fatal(n, err)
	}
}

func TestRefreshVersionIsolation(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	base := cache.Store{DB: pg.Wrap(db)}
	old, newer := base.WithVersion("1"), base.WithVersion("2")
	check(t, old.Set(ctx, "k", []byte("old"), 0))
	opts := cache.FetchOptions{StaleFor: time.Hour}
	fail := errors.New("broken")
	_, err := newer.Fetch(ctx, "k", opts, func(ctx context.Context) ([]byte, error) {
		if got, hit, err := old.Get(ctx, "k"); err != nil || !hit || string(got) != "old" {
			t.Fatal(string(got), hit, err)
		}
		if hit, err := newer.Exists(ctx, "k"); err != nil || hit {
			t.Fatal(hit, err)
		}
		return nil, fail
	})
	if !errors.Is(err, fail) {
		t.Fatal(err)
	}
	if hit, existsErr := old.Exists(ctx, "k"); !hit || existsErr != nil {
		t.Fatal(hit, existsErr)
	}
	_, err = db.Exec(ctx, "UPDATE grail_cache.entries SET expires_at=now()")
	check(t, err)
	got, err := newer.Fetch(ctx, "k", opts, func(ctx context.Context) ([]byte, error) {
		noLoad := func(context.Context) ([]byte, error) { return nil, fail }
		if stale, fetchErr := old.Fetch(ctx, "k", opts, noLoad); fetchErr != nil || string(stale) != "old" {
			t.Fatal(string(stale), fetchErr)
		}
		short, stop := context.WithTimeout(ctx, 40*time.Millisecond)
		defer stop()
		if v, fetchErr := newer.Fetch(short, "k", opts, noLoad); !errors.Is(fetchErr, context.DeadlineExceeded) {
			t.Fatal("wrong stale revision", string(v), fetchErr)
		}
		return []byte("new"), nil
	})
	if err != nil || string(got) != "new" {
		t.Fatal(string(got), err)
	}
	if hit, err := old.Exists(ctx, "k"); hit || err != nil {
		t.Fatal(hit, err)
	}
	if v, hit, err := newer.Get(ctx, "k"); err != nil || !hit || string(v) != "new" {
		t.Fatal(string(v), hit, err)
	}
	var count int
	check(t, db.QueryRow(ctx, "select count(*) from grail_cache.entries").Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
}

func TestBulkFetchVersions(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	ctx := t.Context()
	c := cache.Store{DB: pg.Wrap(db)}
	var calls []string
	load := func(ctx context.Context, key string) ([]byte, error) {
		calls = append(calls, key)
		if key == "missing" {
			return nil, nil
		}
		return []byte("value-" + key), nil
	}
	opts := cache.FetchOptions{SkipNil: true}
	hits, err := c.WithVersion("1").FetchMulti(ctx, []string{"a", "missing", "a", "b"}, opts, load)
	check(t, err)
	if !slices.Equal(calls, []string{"a", "missing", "b"}) || len(hits) != 3 || hits["missing"] != nil {
		t.Fatal(hits, calls)
	}
	if ok, existsErr := c.Exists(ctx, "missing"); ok || existsErr != nil {
		t.Fatal(ok, existsErr)
	}
	calls = nil
	hits, err = c.FetchVersions(ctx, map[string]string{"a": "1", "b": "2"}, opts, load)
	check(t, err)
	if len(hits) != 2 || !slices.Equal(calls, []string{"b"}) {
		t.Fatal(hits, calls)
	}
	opts.Force = true
	calls = nil
	_, err = c.WithVersion("1").FetchMulti(ctx, []string{"a", "a"}, opts, load)
	check(t, err)
	if !slices.Equal(calls, []string{"a"}) {
		t.Fatal(calls)
	}
	_, err = c.WithVersion("3").Fetch(ctx, "a", opts, func(ctx context.Context) ([]byte, error) {
		check(t, c.WithVersion("4").Set(ctx, "a", []byte("winner"), 0))
		return []byte("late"), nil
	})
	check(t, err)
	if got, ok, err := c.WithVersion("4").Get(ctx, "a"); err != nil || !ok || string(got) != "winner" {
		t.Fatal(string(got), ok, err)
	}
}

func TestVersionMigration(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	ctx := t.Context()
	runner := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{cache.Migrations()}}
	check(t, runner.Forward(ctx, 2))
	_, err := db.Exec(ctx, `INSERT INTO grail_cache.entries(namespace,key,value,expires_at) VALUES ('',decode('006b','hex'),'old','infinity')`)
	check(t, err)
	check(t, runner.Forward(ctx, 1))
	store := cache.Store{DB: pg.Wrap(db)}.WithVersion("one")
	if got, ok, err := store.Get(ctx, "k"); err != nil || !ok || string(got) != "old" {
		t.Fatal(string(got), ok, err)
	}
	check(t, store.Set(ctx, "k", nil, 0))
	check(t, (cache.Store{DB: pg.Wrap(db)}).Set(ctx, "legacy", []byte("keep"), 0))
	check(t, runner.Rollback(ctx, 1))
	var n int
	check(t, db.QueryRow(ctx, "select count(*) from grail_cache.entries").Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
	check(t, runner.Forward(ctx, 1))
	if got, ok, err := store.Get(ctx, "legacy"); err != nil || !ok || string(got) != "keep" {
		t.Fatal(string(got), ok, err)
	}
	if hit, err := store.Exists(ctx, "k"); err != nil || hit {
		t.Fatal(hit, err)
	}
}
