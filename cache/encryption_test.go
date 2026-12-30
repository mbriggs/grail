package cache_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func randomKey() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	return b
}

func keyring(t *testing.T, keys ...[]byte) cache.Keyring {
	t.Helper()
	k, err := cache.NewKeyring(keys...)
	check(t, err)
	return k
}

func TestInvalidKeyring(t *testing.T) {
	t.Parallel()
	key := randomKey()
	for _, keys := range [][][]byte{nil, {nil}, {key[:16]}, {key, bytes.Clone(key)}, {key, make([]byte, 33)}} {
		if _, err := cache.NewKeyring(keys...); !errors.Is(err, cache.ErrKeyring) {
			t.Fatal(err)
		}
	}
	db, _ := sqliteStores(t)
	ctx := t.Context()
	store := cache.Typed(db, cache.Text[string]{}).Encrypted(cache.Keyring{})
	if err := store.Set(ctx, "k", "secret", 0); !errors.Is(err, cache.ErrKeyring) {
		t.Fatal(err)
	}
	if ok, err := db.Exists(ctx, "k"); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestPostgresEncryption(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, cache.Migrations())
	raw := cache.Store{DB: pg.Wrap(db), Namespace: "one"}
	other := cache.Store{DB: pg.Wrap(db), Namespace: "two"}
	exerciseEncryption(t, raw.Local(), other.Local(), cache.Typed(raw, cache.Text[string]{}))
}

func TestSQLiteEncryption(t *testing.T) {
	t.Parallel()
	a, _ := sqliteStores(t)
	b, _ := sqliteStores(t)
	a.Namespace = "one"
	b.Namespace = "one"
	sharded, err := cache.NewSharded(map[string]cache.Store{"left": a, "right": b})
	check(t, err)
	a.Namespace = "two"
	b.Namespace = "two"
	other, err := cache.NewSharded(map[string]cache.Store{"left": a, "right": b})
	check(t, err)
	exerciseEncryption(t, sharded.Local(), other.Local(), cache.Typed(sharded, cache.Text[string]{}))
}

func exerciseEncryption(t *testing.T, raw, other cache.Local, plain cache.Values[string]) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	oldKey, newKey := randomKey(), randomKey()
	old := plain.Encrypted(keyring(t, oldKey))
	rotated := plain.Encrypted(keyring(t, oldKey, newKey))
	ring := keyring(t, newKey)
	onlyNew := plain.Encrypted(ring)
	clear(oldKey)
	clear(newKey)
	const secret = "private-catalogue"
	readRaw := func(key string) []byte {
		t.Helper()
		raw.Reset()
		v, ok, err := raw.Get(ctx, key)
		if err != nil || !ok || len(v) == 0 || bytes.Contains(v, []byte(secret)) {
			t.Fatalf("unexpected stored payload hit=%v length=%d err=%v", ok, len(v), err)
		}
		return v
	}
	expect := func(view cache.Values[string], key, want string) {
		t.Helper()
		v, ok, err := view.Get(ctx, key)
		if err != nil || !ok || v != want {
			t.Fatal(ok, err)
		}
	}
	reject := func(view cache.Values[string], key string) {
		t.Helper()
		if v, ok, err := view.Get(ctx, key); !errors.Is(err, cache.ErrDecryption) || ok || v != "" {
			t.Fatal(ok, err)
		}
	}
	check(t, old.Set(ctx, "a", secret, 0))
	first := readRaw("a")
	check(t, old.Set(ctx, "a", secret, 0))
	second := readRaw("a")
	if bytes.Equal(first, second) {
		t.Fatal("same plaintext produced identical ciphertext")
	}
	expect(rotated, "a", secret)
	reject(onlyNew, "a")
	reject(plain, "a")

	// A missing rotation key must never cause automatic repair.
	noLoad := func(context.Context) (string, error) { t.Fatal("loader called"); return "", nil }
	if _, err := onlyNew.Fetch(ctx, "a", cache.FetchOptions{}, noLoad); !errors.Is(err, cache.ErrDecryption) {
		t.Fatal(err)
	}
	if _, err := plain.Fetch(ctx, "a", cache.FetchOptions{}, noLoad); !errors.Is(err, cache.ErrDecryption) {
		t.Fatal(err)
	}
	if !bytes.Equal(readRaw("a"), second) {
		t.Fatal("read changed payload")
	}
	if _, err := rotated.Fetch(ctx, "a", cache.FetchOptions{Force: true}, func(context.Context) (string, error) { return secret, nil }); err != nil {
		t.Fatal(err)
	}
	expect(onlyNew, "a", secret)
	reject(old, "a")

	// Bind entries to their namespace, key and requested revision.
	sealed := readRaw("a")
	check(t, other.Set(ctx, "a", sealed, 0))
	reject(cache.Typed(other, cache.Text[string]{}).Encrypted(ring), "a")
	check(t, raw.Set(ctx, "b", sealed, 0))
	reject(onlyNew, "b")
	check(t, plain.Set(ctx, "b", "plaintext", 0))
	reject(onlyNew, "b")
	check(t, rotated.WithVersion("").Set(ctx, "versioned", secret, 0))
	expect(onlyNew, "versioned", secret)
	expect(onlyNew.WithVersion(""), "versioned", secret)
	check(t, raw.WithVersion("different").Set(ctx, "versioned", readRaw("versioned"), 0))
	reject(onlyNew.WithVersion("different"), "versioned")
	expect(onlyNew.WithVersion("legacy"), "a", secret)

	for i := range sealed {
		damaged := bytes.Clone(sealed)
		damaged[i] ^= 1
		check(t, raw.Set(ctx, "a", damaged, 0))
		reject(onlyNew, "a")
	}
	for _, n := range []int{0, 1, 3, 17, len(sealed) - 1} {
		check(t, raw.Set(ctx, "a", sealed[:n], 0))
		reject(onlyNew, "a")
	}
	check(t, raw.Set(ctx, "a", sealed, 0))
	if hits, err := onlyNew.GetMulti(ctx, "a", "b"); hits != nil || !errors.Is(err, cache.ErrDecryption) {
		t.Fatal(len(hits), err)
	}

	// A local negative lookup can race a write on another connection. Auth
	// errors on the wait path must also stop the loader.
	local := cache.Typed(raw, cache.Text[string]{}).Encrypted(ring)
	if ok, err := local.Exists(ctx, "race"); ok || err != nil {
		t.Fatal(ok, err)
	}
	check(t, old.Set(ctx, "race", secret, 0))
	if _, err := local.Fetch(ctx, "race", cache.FetchOptions{}, noLoad); !errors.Is(err, cache.ErrDecryption) {
		t.Fatal(err)
	}

	local.CompressThreshold = 1024 // Explicit opt-in for this compression compatibility case.
	big := strings.Repeat(secret, 500)
	check(t, local.SetVersions(ctx, map[string]cache.Versioned[string]{
		"large": {Version: "1", Value: big},
		"small": {Version: "\x00", Value: secret},
	}, time.Hour))
	if len(readRaw("large")) >= len(big) {
		t.Fatal("expected compression before encryption")
	}
	expect(onlyNew.WithVersion("1"), "large", big)
	hits, err := onlyNew.GetVersions(ctx, map[string]string{"large": "1", "small": "\x00"})
	if err != nil || hits["large"] != big || hits["small"] != secret {
		t.Fatal(len(hits), err)
	}
	check(t, onlyNew.SetMulti(ctx, map[string]string{"empty": "", "k": secret}, 0))
	expect(local, "empty", "")
	if ok, setIfAbsentErr := rotated.SetIfAbsent(ctx, "new", secret, 0); !ok || setIfAbsentErr != nil {
		t.Fatal(ok, setIfAbsentErr)
	}
	expect(onlyNew, "new", secret)
	hits, err = local.FetchVersions(ctx, map[string]string{"new": "any", "small": "changed"}, cache.FetchOptions{}, func(_ context.Context, k string) (string, error) { return k, nil })
	if err != nil || hits["new"] != secret || hits["small"] != "small" {
		t.Fatal(len(hits), err)
	}
	expect(onlyNew.WithVersion("changed"), "small", "small")
}

func TestEncryptedSizeChange(t *testing.T) {
	t.Parallel()
	db, _ := sqliteStores(t)
	ctx := t.Context()
	store := cache.Typed(db, cache.Text[string]{}).Encrypted(keyring(t, randomKey()))
	store.CompressThreshold = 0
	check(t, store.Set(ctx, "large", "old value", 0))
	check(t, store.Set(ctx, "small", "ok", 0))
	store.MaxBytes = 3
	var rejected error
	store.OnDecodeError = func(err error) { rejected = err }
	if _, ok, err := store.Get(ctx, "large"); err != nil || ok || !errors.Is(rejected, cache.ErrTooLarge) {
		t.Errorf("size miss: %v %v %v", ok, err, rejected)
	}
	if hits, err := store.GetMulti(ctx, "small", "large"); err != nil || len(hits) != 1 || hits["small"] != "ok" {
		t.Errorf("hits: %v %v", hits, err)
	}
	raw, _, err := db.Get(ctx, "large")
	check(t, err)
	raw[len(raw)-1] ^= 1
	check(t, db.Set(ctx, "large", raw, 0))
	load := func(context.Context) (string, error) { return "new", nil }
	if _, err := store.Fetch(ctx, "large", cache.FetchOptions{}, load); !errors.Is(err, cache.ErrDecryption) {
		t.Errorf("unauthenticated repair: %v", err)
	}
	raw[len(raw)-1] ^= 1
	check(t, db.Set(ctx, "large", raw, 0))
	if value, err := store.Fetch(ctx, "large", cache.FetchOptions{}, load); err != nil || value != "new" {
		t.Fatal(value, err)
	}
	if value, ok, err := store.Get(ctx, "large"); err != nil || !ok || value != "new" {
		t.Fatal(value, ok, err)
	}
}
