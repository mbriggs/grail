package cache_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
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
		check(t, a.DB.QueryRowContext(t.Context(), "SELECT min(expires_at) FROM grail_cache_entries WHERE version IS NOT NULL").Scan(&until))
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
	if ok, importErr := binary.Import(ctx, "binary", entry, nil); !ok || importErr != nil {
		t.Fatal(ok, importErr)
	}
	raw.Reset()
	if got, hit, getErr := binary.Get(ctx, "binary"); !hit || getErr != nil || !bytes.Equal(got, bytes.Repeat([]byte{255, 0}, 100)) {
		t.Fatal(got, hit, getErr)
	}
	// Binary versions must survive storage and encryption, including NUL.
	exported, err := hex.DecodeString(binaryRevision)
	check(t, err)
	imported, err := cache.DecodeRailsString(exported, 64)
	check(t, err)
	if ok, importErr := v.Import(ctx, "revision", imported, cache.Text[string]{}); !ok || importErr != nil {
		t.Fatal(ok, importErr)
	}
	raw.Reset()
	for _, revision := range []string{"\xff\x00", "\xff", ""} {
		got, hit, getErr := v.WithVersion(revision).Get(ctx, "revision")
		if getErr != nil || hit != (revision == "\xff\x00") || hit && got != "x" {
			t.Fatal(revision, got, hit, getErr)
		}
	}
	packed, err := hex.DecodeString(legacyRails)
	check(t, err)
	legacy, err := cache.DecodeRailsString(packed, 300)
	check(t, err)
	target := v.WithVersion("v1")
	if ok, importErr := target.Import(ctx, "packed", legacy, cache.Text[string]{}); !ok || importErr != nil {
		t.Fatal(ok, importErr)
	}
	raw.Reset()
	if got, hit, getErr := target.Get(ctx, "packed"); getErr != nil || !hit || got != strings.Repeat("abc", 100) {
		t.Fatal(got, hit, getErr)
	}
	entry = cache.ImportEntry{Payload: []byte("legacy"), Version: entry.Version}
	source := cache.Text[string]{}
	if _, hit, getErr := v.Get(ctx, "key"); hit || getErr != nil {
		t.Fatal(hit, getErr)
	}
	if ok, importErr := v.WithVersion("other").Import(ctx, "key", entry, source); ok || importErr != nil {
		t.Fatal(ok, importErr)
	}
	if ok, importErr := v.Import(ctx, "key", entry, source); !ok || importErr != nil {
		t.Fatal(ok, importErr)
	}
	if got, hit, getErr := v.WithVersion("").Get(ctx, "key"); !hit || getErr != nil || got != "legacy" {
		t.Fatal(got, hit, getErr)
	}
	if _, hit, getErr := v.WithVersion("other").Get(ctx, "key"); hit || getErr != nil {
		t.Fatal(hit, getErr)
	}
	if data, hit, getErr := raw.Get(ctx, "key"); !hit || getErr != nil || bytes.Contains(data, entry.Payload) {
		t.Fatal(hit, getErr)
	}
	if ok, importErr := v.Import(ctx, "key", cache.ImportEntry{Payload: []byte(`"different"`)}, nil); ok || importErr != nil {
		t.Fatal(ok, importErr)
	}
	if ok, importErr := v.Import(ctx, "bad", entry, nil); ok || importErr == nil {
		t.Fatal(ok, importErr)
	}
	entry.ExpiresAt = time.Now().Add(-time.Minute)
	if ok, importErr := v.Import(ctx, "expired", entry, source); ok || importErr != nil {
		t.Fatal(ok, importErr)
	}
	entry.Version = nil
	entry.ExpiresAt = time.Time{}
	if ok, importErr := v.Import(ctx, "permanent", entry, source); !ok || importErr != nil {
		t.Fatal(ok, importErr)
	}
	_, err = v.Fetch(ctx, "lease", cache.FetchOptions{}, func(ctx context.Context) (string, error) {
		if ok, importErr := v.Import(ctx, "lease", entry, source); ok || importErr != nil {
			t.Fatal(ok, importErr)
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

// ActiveSupport::Cache::SerializerWithFallback[:marshal_7_0] compresses
// the packed array, including the expiry and the second string's :E link.
const legacyRails = "01789c63e188e6f05462d2614c4c4a1e454422362b36d7903461134303231313130b03033d4323534f25f63243366b861000b34379a9"

func TestRailsPackedStrings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		expiry              time.Time
		hex, value, version string
		unversioned         bool
	}{
		{hex: "0004085b06492208666f6f063a064554", value: "foo", version: "", unversioned: true, expiry: time.Time{}},
		{hex: "0004085b08492208666f6f063a06455430492208626172063b0054", value: "foo", version: "bar", unversioned: false, expiry: time.Time{}},
		{hex: "0004085b08492208666f6f063a064554304006", value: "foo", version: "foo", unversioned: false, expiry: time.Time{}},
		{hex: "0004085b082206ff6613343130323434343830302e3132354006", value: "\xff", version: "\xff", unversioned: false, expiry: importExpiry},
		{hex: "0004085b08492208666f6f063a064554302200", value: "foo", version: "", unversioned: false, expiry: time.Time{}},
		{hex: "0004085b07492208666f6f063a064554660630", value: "foo", version: "", unversioned: true, expiry: time.Unix(0, 0)},
		{hex: "0004085b082206786613343130323434343830302e3132352207ff00", value: "x", version: "\xff\x00", unversioned: false, expiry: importExpiry},
		{hex: legacyRails, value: strings.Repeat("abc", 100), version: "v1", unversioned: false, expiry: importExpiry},
	} {
		data, err := hex.DecodeString(tc.hex)
		check(t, err)
		limit := max(len(tc.value), len(tc.version))
		got, err := cache.DecodeRailsString(data, limit)
		if err != nil || string(got.Payload) != tc.value || (got.Version == nil) != tc.unversioned || got.Version != nil && *got.Version != tc.version || !got.ExpiresAt.Equal(tc.expiry) {
			t.Fatalf("%s: %+v, %v", tc.hex, got, err)
		}
		if _, err := cache.DecodeRailsString(data, limit-1); !errors.Is(err, cache.ErrTooLarge) {
			t.Fatal(tc.hex, err)
		}
		for i := range data {
			if _, err := cache.DecodeRailsString(data[:i], 512); !errors.Is(err, cache.ErrCorrupt) {
				t.Fatalf("prefix %d of %s: %v", i, tc.hex, err)
			}
		}
		if _, err := cache.DecodeRailsString(append(data, 0), 512); err == nil {
			t.Fatal("trailing data", tc.hex)
		}
	}
	oversized, err := cache.Zlib{}.Compress(bytes.Repeat([]byte("a"), 4096))
	check(t, err)
	if _, err := cache.DecodeRailsString(append([]byte{1}, oversized...), 128); !errors.Is(err, cache.ErrTooLarge) {
		t.Fatal(err)
	}
	const prefix = "\x00\x04\x08["
	for _, tail := range []string{"\x06i/", "\x06@\x00", "\x06I\"\x06v\x06;\x00T", "\x07\"\x00f\x07-1", "\x07\"\x00f\x08NaN", "\x07\"\x00f\x08inf", "\x07\"\x000", "\x08\"\x000@\x00", "\x08\"\x000@\x07", "\x08\"\x000I\"\x06v\x06;\x00T", "\x09\"\x00000"} {
		if _, err := cache.DecodeRailsString([]byte(prefix+tail), 512); err == nil {
			t.Fatalf("accepted %q", tail)
		}
	}
}

func TestRailsPackedFraming(t *testing.T) {
	for _, tc := range []struct {
		want error
		raw  string
	}{
		{raw: "i/", want: cache.ErrUnknownFormat},
		{raw: "[\x06i/", want: cache.ErrUnknownFormat},
		{raw: "[\x07\"\x00f" + string(byte(33+5)) + strings.Repeat("1", 33), want: cache.ErrCorrupt},
		{raw: "[\x08\"\x00f\x060@\x06x", want: cache.ErrCorrupt},
	} {
		if _, err := cache.DecodeRailsString([]byte("\x00\x04\x08"+tc.raw), 128); !errors.Is(err, tc.want) {
			t.Errorf("record %x: got %v, want %v", tc.raw, err, tc.want)
		}
	}
}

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
		size := len(revision)
		if size > 512 {
			return cache.ImportEntry{}, errors.New("revision exceeds the fixture's decode budget")
		}
		data := append(frame[:15:15], revision...)
		binary.LittleEndian.PutUint32(data[11:], uint32(size))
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
	lib := testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	out, err := testcases.Ruby(t.Context(), "-I"+lib, "-ractive_support", "-ractive_support/cache/coder", "-ractive_support/cache/serializer_with_fallback", "-e", `
	coder=ActiveSupport::Cache::Coder.new(Marshal,Zlib)
	["茶"*100,"\xff".b,"".encode("US-ASCII")].each do |value|
		puts coder.dump_compressed(ActiveSupport::Cache::Entry.new(value, version: "v1"),16).unpack1("H*")
	end
	[122,123,255,256,65535,65536].each do |size|
		[("a"*size).b, ("a"*size).encode("US-ASCII"), "\x04\x08"+"a"*(size-2)].each do |v|
			puts coder.dump_compressed(ActiveSupport::Cache::Entry.new("茶"*100,version:v),16).unpack1("H*")
		end
	end
	legacy=ActiveSupport::Cache::SerializerWithFallback[:marshal_7_0]
	reader=ActiveSupport::Cache::Coder.new(ActiveSupport::Cache::SerializerWithFallback[:marshal_7_1],Zlib)
	["茶"*100,"\xff\x00".b,"".encode("US-ASCII")].product(
	  [nil,"","\xff\x00".b,0.to_s],[nil,0,4102444800.125],[1,1024]
	).each do |v,rev,expiry,threshold|
	  data=legacy.dump_compressed(ActiveSupport::Cache::Entry.new(v,version:rev,expires_at:expiry),threshold)
	  loaded=reader.load(data)
	  raise "fallback mismatch" unless [loaded.value,loaded.version,loaded.expires_at]==[v,rev,expiry]
	  puts data.unpack1("H*"), reader.dump(loaded).unpack1("H*")
	end
	["foo".freeze, "\xff".b.freeze, "".freeze, ("tea"*100).freeze].product([nil,4102444800.125],[1,1024]).each do |v,expiry,threshold|
	  data=legacy.dump_compressed(ActiveSupport::Cache::Entry.new(v,version:v,expires_at:expiry),threshold)
	  loaded=reader.load(data)
	  raise "shared string mismatch" unless loaded.value.equal?(loaded.version)
	  puts data.unpack1("H*"), reader.dump(loaded).unpack1("H*")
	end`).Output()
	if err != nil {
		var failed *exec.ExitError
		if errors.As(err, &failed) {
			t.Fatal(err, string(failed.Stderr))
		}
		t.Fatal(err)
	}
	lines := strings.Fields(string(out))
	if len(lines) != 21+2*(72+16) {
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
	// Rails reads each 7.0 entry through its fallback, then rewrites it
	// in 7.1 format. Both encodings must produce the same Go entry.
	decode := func(encoded string) cache.ImportEntry {
		t.Helper()
		data, err := hex.DecodeString(encoded)
		check(t, err)
		got, err := cache.DecodeRailsString(data, 512)
		check(t, err)
		return got
	}
	for i := 21; i < len(lines); i += 2 {
		old, current := decode(lines[i]), decode(lines[i+1])
		if !reflect.DeepEqual(old, current) {
			t.Fatalf("legacy %s differs from current %s", lines[i], lines[i+1])
		}
	}
}

func FuzzRailsString(f *testing.F) {
	data, _ := hex.DecodeString(compressedRails)
	f.Add(data)
	binary, _ := hex.DecodeString(binaryRails)
	f.Add(binary)
	legacy, _ := hex.DecodeString(legacyRails)
	f.Add(legacy)
	f.Add([]byte("\x00\x04\x08[\x08I\"\x06x\x06:\x06ET0I\"\x06v\x06;\x00T"))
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
		// Keep the compression and array headers intact while mutating
		// the members, including malformed strings and expiry fields.
		if len(b) > 0 && len(b) <= 512 && b[0] == 0 {
			raw := append([]byte("\x04\x08["), bytes.TrimPrefix(b[1:], []byte("\x04\x08["))...)
			compressed, err := cache.Zlib{}.Compress(raw)
			check(t, err)
			plain, plainErr := cache.DecodeRailsString(append([]byte{0}, raw...), 512)
			packed, packedErr := cache.DecodeRailsString(append([]byte{1}, compressed...), 512)
			if !errors.Is(packedErr, plainErr) || !reflect.DeepEqual(plain, packed) {
				t.Fatalf("compression changed result: %v, %v", plainErr, packedErr)
			}
		}
	})
}
