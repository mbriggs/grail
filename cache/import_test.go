package cache_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"grail/cache"
	"grail/internal/testdb"
)

func TestCacheImport(t *testing.T) {
	t.Parallel()
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t, cache.Migrations())
		exerciseImport(t, cache.Postgres{DB: db}.Local())
		var until time.Time
		check(t, db.QueryRow(t.Context(), "SELECT expires_at FROM grail_cache.entries WHERE version IS NOT NULL").Scan(&until))
		if !until.Equal(importExpiry) {
			t.Fatal(until)
		}
	})
	t.Run("sqlite", func(t *testing.T) {
		a, _ := sqliteStores(t)
		exerciseImport(t, a.Local())
		var until int64
		check(t, a.DB.QueryRow("SELECT expires_at FROM grail_cache_entries WHERE version IS NOT NULL").Scan(&until))
		if until != importExpiry.UnixMicro() {
			t.Fatal(until)
		}
	})
	t.Run("sharded", func(t *testing.T) {
		a, _ := sqliteStores(t)
		b, _ := sqliteStores(t)
		s, err := cache.NewSharded(map[string]cache.SQLite{"a": a, "b": b})
		check(t, err)
		exerciseImport(t, s.Local())
	})
}

var importExpiry = time.Now().Add(time.Hour).Truncate(time.Microsecond)

func exerciseImport(t *testing.T, raw cache.Local) {
	ctx := t.Context()
	ring, err := cache.NewKeyring(make([]byte, 32))
	check(t, err)
	v := cache.Typed[string](raw, nil).Encrypted(ring)
	v, err = v.WithFormats(3)
	check(t, err)
	rev := ""
	entry := cache.ImportEntry{Payload: []byte("legacy"), Version: &rev, ExpiresAt: importExpiry}
	source := cache.Text[string]{}
	if _, hit, err := v.Get(ctx, "key"); hit || err != nil {
		t.Fatal(hit, err)
	}
	if ok, err := v.WithVersion("other").Import(ctx, "key", entry, source); ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := v.Import(ctx, "key", entry, source); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if got, hit, err := v.WithVersion("").Get(ctx, "key"); !hit || err != nil || got != "legacy" {
		t.Fatal(got, hit, err)
	}
	if _, hit, err := v.WithVersion("other").Get(ctx, "key"); hit || err != nil {
		t.Fatal(hit, err)
	}
	if data, hit, err := raw.Get(ctx, "key"); !hit || err != nil || bytes.Contains(data, entry.Payload) {
		t.Fatal(hit, err)
	}
	if ok, err := v.Import(ctx, "key", cache.ImportEntry{Payload: []byte(`"different"`)}, nil); ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := v.Import(ctx, "bad", entry, nil); ok || err == nil {
		t.Fatal(ok, err)
	}
	entry.ExpiresAt = time.Now().Add(-time.Minute)
	if ok, err := v.Import(ctx, "expired", entry, source); ok || err != nil {
		t.Fatal(ok, err)
	}
	entry.Version = nil
	entry.ExpiresAt = time.Time{}
	if ok, err := v.Import(ctx, "permanent", entry, source); !ok || err != nil {
		t.Fatal(ok, err)
	}
	_, err = v.Fetch(ctx, "lease", cache.FetchOptions{}, func(ctx context.Context) (string, error) {
		if ok, err := v.Import(ctx, "lease", entry, source); ok || err != nil {
			t.Fatal(ok, err)
		}
		return "winner", nil
	})
	check(t, err)
	raw.Reset()
	if got, hit, err := v.Get(ctx, "lease"); !hit || err != nil || got != "winner" {
		t.Fatal(got, hit, err)
	}
	v.MaxBytes = 5
	if ok, err := v.Import(ctx, "big", entry, source); ok || !errors.Is(err, cache.ErrTooLarge) {
		t.Fatal(ok, err)
	}
}

const compressedRails = "001182000010c0ec4fdc4100000000789c4b4c4a4e1c45c42100884d72d9"

func TestRailsStrings(t *testing.T) {
	t.Parallel()
	data, err := hex.DecodeString(compressedRails)
	check(t, err)
	got, err := cache.DecodeRailsString(data, 300)
	check(t, err)
	if string(got.Payload) != strings.Repeat("abc", 100) || got.Version == nil || *got.Version != "" || got.ExpiresAt.UnixMicro() != 1900000000250000 {
		t.Fatal(got)
	}
	if _, err := cache.DecodeRailsString(data, 299); !errors.Is(err, cache.ErrTooLarge) {
		t.Fatal(err)
	}
	for _, invalid := range [][]byte{data[:14], data[:len(data)-1], append(data, 0), []byte("raw")} {
		if _, err := cache.DecodeRailsString(invalid, 300); err == nil {
			t.Fatal(invalid)
		}
	}
	for _, object := range []string{"001101000000000000f0bfffffffff0408692f", "001102000000000000f0bf05000000040822067678"} {
		b, err := hex.DecodeString(object)
		check(t, err)
		if _, err := cache.DecodeRailsString(b, 300); !errors.Is(err, cache.ErrUnknownFormat) {
			t.Fatal(err)
		}
	}
}

func TestLiveRailsStrings(t *testing.T) {
	t.Parallel()
	lib := os.Getenv("GRAIL_ACTIVE_SUPPORT_LIB")
	if lib == "" {
		t.Skip("set GRAIL_ACTIVE_SUPPORT_LIB to rails/activesupport/lib")
	}
	out, err := exec.CommandContext(t.Context(), "ruby", "-I"+lib, "-ractive_support/cache/coder", "-e", `
	coder=ActiveSupport::Cache::Coder.new(Marshal,Zlib)
	["茶"*100,"\xff".b,"".encode("US-ASCII")].each do |value|
		puts coder.dump_compressed(ActiveSupport::Cache::Entry.new(value, version: "v1"),16).unpack1("H*")
	end`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	lines := strings.Fields(string(out))
	if len(lines) != 3 {
		t.Fatal(lines)
	}
	for i, want := range []string{strings.Repeat("茶", 100), "\xff", ""} {
		data, err := hex.DecodeString(lines[i])
		check(t, err)
		got, err := cache.DecodeRailsString(data, 512)
		check(t, err)
		if string(got.Payload) != want || got.Version == nil || *got.Version != "v1" || !got.ExpiresAt.IsZero() {
			t.Fatal(got)
		}
	}
}

func FuzzRailsString(f *testing.F) {
	data, _ := hex.DecodeString(compressedRails)
	f.Add(data)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		got, err := cache.DecodeRailsString(b, 512)
		if err == nil && (len(got.Payload) > 512 || (got.Version != nil && len(*got.Version) > 512)) {
			t.Fatal("size limit exceeded")
		}
	})
}
