package cache_test

import (
	"bytes"
	"context"
	"encoding/binary"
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
		check(t, db.QueryRow(t.Context(), "SELECT min(expires_at) FROM grail_cache.entries WHERE version IS NOT NULL").Scan(&until))
		if !until.Equal(importExpiry) {
			t.Fatal(until)
		}
	})
	t.Run("sqlite", func(t *testing.T) {
		a, _ := sqliteStores(t)
		exerciseImport(t, a.Local())
		var until int64
		check(t, a.DB.QueryRow("SELECT min(expires_at) FROM grail_cache_entries WHERE version IS NOT NULL").Scan(&until))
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

// Active Support Cache::Coder.dump_compressed with an empty version,
// binary "\xff\x00" repeated 100 times and expires_at 4102444800.125.
const binaryRails = "001183000004e0ca90ee4100000000789cfbcff07f5840004f9d639d"

var importExpiry = time.Unix(4102444800, 125000000)

func exerciseImport(t *testing.T, raw cache.Local) {
	ctx := t.Context()
	ring, err := cache.NewKeyring(make([]byte, 32))
	check(t, err)
	v := cache.Typed[string](raw, nil).Encrypted(ring)
	v, err = v.WithFormats(3)
	check(t, err)
	data, err := hex.DecodeString(binaryRails)
	check(t, err)
	entry, err := cache.DecodeRailsString(data, 200)
	check(t, err)
	binary := cache.Typed(raw, cache.Bytes{}).Encrypted(ring).WithVersion("")
	if ok, err := binary.Import(ctx, "binary", entry, nil); !ok || err != nil {
		t.Fatal(ok, err)
	}
	raw.Reset()
	if got, hit, err := binary.Get(ctx, "binary"); !hit || err != nil || !bytes.Equal(got, bytes.Repeat([]byte{255, 0}, 100)) {
		t.Fatal(got, hit, err)
	}
	// Binary versions must survive storage and encryption, including NUL.
	exported, err := hex.DecodeString(binaryRevision)
	check(t, err)
	imported, err := cache.DecodeRailsString(exported, 64)
	check(t, err)
	if ok, err := v.Import(ctx, "revision", imported, cache.Text[string]{}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	raw.Reset()
	for _, revision := range []string{"\xff\x00", "\xff", ""} {
		got, hit, err := v.WithVersion(revision).Get(ctx, "revision")
		if err != nil || hit != (revision == "\xff\x00") || hit && got != "x" {
			t.Fatal(revision, got, hit, err)
		}
	}
	entry = cache.ImportEntry{Payload: []byte("legacy"), Version: entry.Version}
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
	for i := range data {
		if _, err := cache.DecodeRailsString(data[:i], 300); !errors.Is(err, cache.ErrCorrupt) {
			t.Fatalf("prefix of %d bytes: %v", i, err)
		}
	}
	for _, i := range []int{15, len(data) - 1} {
		broken := bytes.Clone(data)
		broken[i] ^= 1
		if _, err := cache.DecodeRailsString(broken, 300); !errors.Is(err, cache.ErrCorrupt) {
			t.Fatalf("corruption at %d: %v", i, err)
		}
	}
	if _, err := cache.DecodeRailsString(append(data, 0), 300); !errors.Is(err, cache.ErrCorrupt) {
		t.Fatal(err)
	}
	for _, object := range []string{"001101000000000000f0bfffffffff0408692f", "001102000000000000f0bf1d000000040849220676063a0d656e636f64696e67220f49534f2d383835392d3178"} {
		b, err := hex.DecodeString(object)
		check(t, err)
		if _, err := cache.DecodeRailsString(b, 300); !errors.Is(err, cache.ErrUnknownFormat) {
			t.Fatal(err)
		}
	}
}

// Cache::Coder.dump with a binary, empty binary, US-ASCII or
// Marshal-prefixed UTF-8 revision. The last byte is the value.
const binaryRevision = "001102000000000000f0bf0600000004082207ff0078"

var railsRevisions = map[string]string{
	binaryRevision: "\xff\x00",
	"001102000000000000f0bf040000000408220078":                       "",
	"001102000000000000f0bf0b000000040849220676063a06454678":         "v",
	"001102000000000000f0bf0f000000040849220a0408e88cb6063a06455478": "\x04\x08茶",
}

func TestRailsRevisions(t *testing.T) {
	for encoded, want := range railsRevisions {
		data, err := hex.DecodeString(encoded)
		check(t, err)
		n := len(data) - 16
		got, err := cache.DecodeRailsString(data, n)
		if err != nil || got.Version == nil || *got.Version != want || string(got.Payload) != "x" {
			t.Fatalf("%q: %+v %v", want, got, err)
		}
		if _, err := cache.DecodeRailsString(data, n-1); !errors.Is(err, cache.ErrTooLarge) {
			t.Fatal(err)
		}
		// Moving the payload boundary cannot turn a partial string into
		// a version or hide bytes after a complete string.
		for size := 2; size <= n+1; size++ {
			if size == n {
				continue
			}
			binary.LittleEndian.PutUint32(data[11:], uint32(size))
			if _, err := cache.DecodeRailsString(data, 64); err == nil {
				t.Fatalf("%q accepted length %d", want, size)
			}
		}
	}
}

func TestRailsRevisionLengths(t *testing.T) {
	frame, err := hex.DecodeString(binaryRevision)
	check(t, err)
	decode := func(revision string) (cache.ImportEntry, error) {
		data := append(frame[:15:15], revision...)
		binary.LittleEndian.PutUint32(data[11:], uint32(len(revision)))
		return cache.DecodeRailsString(data, 512)
	}
	const literal = "\x04\x08\""
	value := strings.Repeat("a", 123)
	got, err := decode(literal + "\x01\x7b" + value)
	if err != nil || got.Version == nil || *got.Version != value {
		t.Fatal(got, err)
	}
	for _, raw := range []string{"\x05", "\xff", "\x01\x01x", "\x02\x7b\x00" + value, "\x04\xff\xff\xff\xff"} {
		if _, err := decode(literal + raw); !errors.Is(err, cache.ErrCorrupt) {
			t.Fatalf("length %x: %v", raw, err)
		}
	}
	for _, raw := range []string{"i/", "@\x00", "I\"\x06v\x06:\x06EX"} {
		if _, err := decode("\x04\x08" + raw); !errors.Is(err, cache.ErrUnknownFormat) {
			t.Fatalf("unsupported %x: %v", raw, err)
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
	end
	[122,123,255,256,65535,65536].each do |size|
		[("a"*size).b, ("a"*size).encode("US-ASCII"), "\x04\x08"+"a"*(size-2)].each do |v|
			puts coder.dump_compressed(ActiveSupport::Cache::Entry.new("茶"*100,version:v),16).unpack1("H*")
		end
	end`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	lines := strings.Fields(string(out))
	if len(lines) != 21 {
		t.Fatal(len(lines))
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
	for i, n := range []int{122, 123, 255, 256, 65535, 65536} {
		plain := strings.Repeat("a", n)
		for j, want := range []string{plain, plain, "\x04\x08" + plain[2:]} {
			data, err := hex.DecodeString(lines[3+i*3+j])
			check(t, err)
			got, err := cache.DecodeRailsString(data, 128<<10)
			if err != nil || got.Version == nil || *got.Version != want || string(got.Payload) != strings.Repeat("茶", 100) {
				t.Fatalf("size %d encoding %d: %v", n, j, err)
			}
		}
	}
}

func FuzzRailsString(f *testing.F) {
	data, _ := hex.DecodeString(compressedRails)
	f.Add(data)
	binary, _ := hex.DecodeString(binaryRails)
	f.Add(binary)
	for encoded := range railsRevisions {
		b, _ := hex.DecodeString(encoded)
		f.Add(b)
	}
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		got, err := cache.DecodeRailsString(b, 512)
		if err != nil && !errors.Is(err, cache.ErrCorrupt) && !errors.Is(err, cache.ErrUnknownFormat) && !errors.Is(err, cache.ErrTooLarge) {
			t.Fatal(err)
		}
		if err == nil && (len(got.Payload) > 512 || (got.Version != nil && len(*got.Version) > 512)) {
			t.Fatal("size limit exceeded")
		}
	})
}
