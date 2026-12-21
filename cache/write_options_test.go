package cache_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestLiveRailsWriteOptions(t *testing.T) {
	t.Parallel()
	lib := testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	out, err := testcases.Ruby(t.Context(), "-I"+lib, "-e", `
require "active_support"
require "active_support/cache"
require "active_support/cache/memory_store"
c = ActiveSupport::Cache::MemoryStore.new(expires_in: 3600, version: "old")
puts c.fetch("a") { |_, w| w.expires_at = Time.now + 120; w.version = "new"; "a" }
puts c.read("a").inspect
puts c.fetch("a", version: "new") { raise "miss" }
puts c.fetch("b") { |_, w| w.expires_at = Time.at(0); w.expires_in = 3600; "b" }
puts c.read("b")
puts c.read("b", version: "new").inspect
`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	runWriteOptions(t, strings.TrimSpace(string(out)))
}

func TestWriteOptions(t *testing.T) {
	t.Parallel()
	runWriteOptions(t, "a\nnil\na\nb\nb\nnil")
}

func runWriteOptions(t *testing.T, want string) {
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cache.Migrations())
		p := cache.Store{DB: pg.Wrap(db)}
		checkSkippedPublication(t, p.WithVersion("old"))
		s, err := cache.NewSharded(map[string]cache.Store{"one": p})
		check(t, err)
		exerciseWriteOptions(t, s, p.Local(), want, func(key string) int64 {
			var at time.Time
			check(t, db.QueryRow(t.Context(), "SELECT expires_at FROM grail_cache.entries WHERE key=$1", []byte("\x00"+key)).Scan(&at))
			return at.UnixMicro()
		}, func() {
			_, err := db.Exec(t.Context(), "UPDATE grail_cache.entries SET refresh_until=now() WHERE refresh_token IS NOT NULL")
			check(t, err)
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		p, other := sqliteStores(t)
		checkSkippedPublication(t, p.WithVersion("old"))
		s, err := cache.NewSharded(map[string]cache.Store{"one": p})
		check(t, err)
		exerciseWriteOptions(t, s, other.Local(), want, func(key string) int64 {
			var at int64
			check(t, cachePool(t, other).QueryRowContext(t.Context(), "SELECT expires_at FROM grail_cache_entries WHERE key=?", []byte("\x00"+key)).Scan(&at))
			return at
		}, func() {
			_, err := other.DB.Exec(t.Context(), "UPDATE grail_cache_entries SET refresh_until=0 WHERE refresh_token IS NOT NULL")
			check(t, err)
		})
	})
}

func exerciseWriteOptions(t *testing.T, s cache.Sharded, other cache.Local, want string, deadline func(string) int64, expire func()) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ring := keyring(t, randomKey())
	store := cache.Typed[string](s.Local(), nil).Encrypted(ring).WithVersion("old")
	remote := cache.Typed[string](other, nil).Encrypted(ring)
	opts := cache.FetchOptions{TTL: time.Hour}
	at := time.Now().Add(2 * time.Minute).In(time.FixedZone("east", 19800))
	a, err := store.FetchWith(ctx, "a", opts, func(_ context.Context, w *cache.WriteOptions) (string, error) {
		if v, ok := w.Version(); !ok || v != "old" || w.TTL() != opts.TTL {
			t.Fatal(v, ok, w.TTL())
		}
		w.ExpiresAt(at)
		if d, ok := w.Deadline(); !ok || d.UnixMicro() != at.UnixMicro() || w.TTL() != 0 {
			t.Fatal(d, ok, w.TTL())
		}
		w.SetVersion("new")
		return "a", nil
	})
	check(t, err)
	if got := deadline("a"); got != at.UnixMicro() {
		t.Fatalf("absolute expiry %d want %d", got, at.UnixMicro())
	}
	read := func(v cache.Values[string], key string) string {
		value, ok, getErr := v.Get(ctx, key)
		check(t, getErr)
		if !ok {
			return "nil"
		}
		return value
	}
	hit, err := store.WithVersion("new").FetchWith(ctx, "a", opts, func(context.Context, *cache.WriteOptions) (string, error) { t.Fatal("loaded hit"); return "", nil })
	check(t, err)
	b, err := store.FetchWith(ctx, "b", opts, func(_ context.Context, w *cache.WriteOptions) (string, error) {
		w.ExpiresAt(time.Unix(0, 0))
		w.ExpiresIn(time.Hour)
		if _, ok := w.Deadline(); ok {
			t.Fatal("retained deadline")
		}
		return "b", nil
	})
	check(t, err)
	got := strings.Join([]string{a, read(store, "a"), hit, b, read(store, "b"), read(store.WithVersion("new"), "b")}, "\n")
	if got != want || read(remote.WithVersion("new"), "a") != "a" || read(remote.WithVersion("old"), "b") != "b" {
		t.Fatalf("local or persisted version mismatch: %q want %q", got, want)
	}
	if deadline("b") < at.UnixMicro() {
		t.Fatal("second key inherited first deadline")
	}
	checkPublication(t, s, other, deadline, expire)
}

func checkPublication(t *testing.T, s cache.Sharded, other cache.Local, deadline func(string) int64, expire func()) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	opts := cache.FetchOptions{TTL: time.Hour}
	local := s.Local()
	for _, invalid := range []func(*cache.WriteOptions){
		func(w *cache.WriteOptions) { w.ExpiresAt(time.Time{}) },
		func(w *cache.WriteOptions) { w.ExpiresIn(time.Nanosecond) },
		func(w *cache.WriteOptions) { w.ExpiresAt(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)) },
	} {
		_, err := local.FetchWith(ctx, "late", opts, func(_ context.Context, w *cache.WriteOptions) ([]byte, error) {
			invalid(w)
			return []byte("invalid"), nil
		})
		if err == nil || ctx.Err() != nil {
			t.Fatal(err)
		}
	}
	var late time.Time
	delayed := cache.WithObserver(ctx, func(_ context.Context, event cache.Event) {
		if event.Kind == cache.Generate {
			time.Sleep(time.Until(late))
		}
	})
	value, err := local.FetchWith(delayed, "late", opts, func(_ context.Context, w *cache.WriteOptions) ([]byte, error) {
		w.ExpiresIn(0)
		late = time.Now().Add(2 * time.Millisecond)
		w.ExpiresAt(late)
		return []byte("late"), nil
	})
	check(t, err)
	_, hit, err := local.Get(ctx, "late")
	if err != nil || hit || string(value) != "late" || deadline("late") != late.UnixMicro() {
		t.Fatal("expired publication", value, hit, err)
	}
	at := time.Now().Add(time.Hour)
	value, err = s.FetchWith(ctx, "race", opts, func(ctx context.Context, w *cache.WriteOptions) ([]byte, error) {
		w.ExpiresAt(time.Unix(1, 0))
		w.SetVersion("lost")
		expire()
		_, fetchWithErr := other.FetchWith(ctx, "race", opts, func(_ context.Context, w *cache.WriteOptions) ([]byte, error) {
			w.SetVersion("")
			w.ExpiresAt(at)
			return []byte("winner"), nil
		})
		return []byte("loser"), fetchWithErr
	})
	check(t, err)
	current, hit, err := s.WithVersion("").Get(ctx, "race")
	if err != nil || !hit || string(current) != "winner" || string(value) != "loser" || deadline("race") != at.UnixMicro() {
		t.Fatal("lost fence", current, value, hit, err)
	}
	if _, hit, err := s.WithVersion("lost").Get(ctx, "race"); err != nil || hit {
		t.Fatal("wrong version", hit, err)
	}
}

func checkSkippedPublication(t *testing.T, store interface {
	leaseStore
	FetchWith(context.Context, string, cache.FetchOptions, func(context.Context, *cache.WriteOptions) ([]byte, error)) ([]byte, error)
}) {
	ctx := t.Context()
	check(t, store.Set(ctx, "skip", []byte("original"), 0))
	value, err := store.FetchWith(ctx, "skip", cache.FetchOptions{Force: true, SkipNil: true}, func(_ context.Context, w *cache.WriteOptions) ([]byte, error) {
		w.SetVersion("new")
		w.ExpiresAt(time.Unix(1, 0))
		return nil, nil
	})
	if err != nil || value != nil {
		t.Fatal(value, err)
	}
	previous, ok, err := store.Get(ctx, "skip")
	if err != nil || !ok || string(previous) != "original" {
		t.Fatal(previous, ok, err)
	}
}
