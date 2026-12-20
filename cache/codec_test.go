package cache

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestCompressionThreshold(t *testing.T) {
	t.Parallel()
	type html string
	v := Typed(SQLite{}, Text[html]{})
	for _, n := range []int{0, 100, 1023, 1024, 2048} {
		input := html(strings.Repeat("x", n))
		data, err := v.encode(input)
		if err != nil {
			t.Fatal(err)
		}
		if compressed := len(data) < headerSize+n; compressed != (n >= 1024) {
			t.Fatal(n, len(data))
		}
		if got, hit := v.decode(data); !hit || got != input {
			t.Fatal(n, hit)
		}
	}
	random := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- Reproducible compression fixture.
	buf := make([]byte, 4096)
	for i := range buf {
		buf[i] = byte(random.Uint32() & 0xff)
	}
	data, err := v.encode(html(buf))
	if err != nil || !bytes.Equal(data[headerSize:], buf) {
		t.Fatal(len(data), err)
	}
	v.CompressThreshold = 1
	input := html(strings.Repeat("a", 128))
	data, err = v.encode(input)
	if err != nil || len(data) >= 128 {
		t.Fatal(len(data), err)
	}
	v.CompressThreshold = 0
	flat, err := v.encode(input)
	if err != nil || len(flat) != headerSize+128 {
		t.Fatal(len(flat), err)
	}
	v.MaxBytes = 128
	if got, hit := v.decode(data); !hit || got != input {
		t.Fatal(got, hit)
	}
	v.MaxBytes--
	for _, b := range [][]byte{flat, data} {
		if _, _, err := v.unpack(b); !errors.Is(err, ErrTooLarge) {
			t.Fatal(err)
		}
	}
}

func TestDamagedValues(t *testing.T) {
	t.Parallel()
	v := Typed(SQLite{}, Text[string]{})
	for _, n := range []int{100, 2048} {
		data, err := v.encode(strings.Repeat("z", n))
		if err != nil {
			t.Fatal(err)
		}
		for i := range data {
			if _, ok := v.decode(data[:i]); ok {
				t.Fatalf("accepted %d of %d bytes", i, len(data))
			}
		}
		for _, i := range []int{0, 2, 3, 5, len(data) - 1} {
			changed := bytes.Clone(data)
			changed[i] ^= 8
			if _, ok := v.decode(changed); ok {
				t.Fatalf("accepted damage at %d", i)
			}
		}
		if _, ok := v.decode(append(data, 0)); ok {
			t.Fatal("accepted trailing data")
		}
	}
}

func FuzzDecode(f *testing.F) {
	base := Typed(SQLite{}, Text[string]{})
	v, err := base.WithFormats(127, Format[string]{ID: 0, Codec: Text[string]{}})
	if err != nil {
		f.Fatal(err)
	}
	v.MaxBytes = 4096
	for _, value := range []string{"", "abcdef", strings.Repeat("hello", 500)} {
		for _, writer := range []Values[string]{base, v} {
			data, err := writer.encode(value)
			if err != nil {
				f.Fatal(err)
			}
			f.Add(data)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		value, ok := v.decode(data)
		if ok {
			if len(value) > v.MaxBytes {
				t.Fatal("oversize value")
			}
			encoded, err := v.encode(value)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := v.decode(encoded); !ok || got != value {
				t.Fatal("failed round trip")
			}
		}
	})
}

// Ruby OpenSSL AES-256-GCM with key bytes 0..31, salt 32..63, IV 1..12 and the
// Grail associated data for catalog / sku:9 / v1. This pins the wire format
// independently of Go's Seal implementation.
func TestOpenSSLEnvelope(t *testing.T) {
	t.Parallel()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	k, err := NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := hex.DecodeString("4745027ec3facfce94ef14104c5fa399c6f340013bfc269594ef649228e9a74bab00f042efc91d5acc6fbee31a382e80d42388fe202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f0102030405060708090a0b0cfcba364f8989da541f4c0e1f373fd32a542bf1fbdcf64a")
	if err != nil {
		t.Fatal(err)
	}
	frame, err := k.open("catalog", "sku:9", version{"v1", true}, data)
	if err != nil || string(frame) != "a frame" {
		t.Fatal(err)
	}
}

func FuzzEncryptedValues(f *testing.F) {
	k, err := NewKeyring(bytes.Repeat([]byte{5}, 32))
	if err != nil {
		f.Fatal(err)
	}
	v := Typed(SQLite{Namespace: "n"}, Bytes{}).Encrypted(k).WithVersion("r")
	v.MaxBytes = 4096
	sealed, err := v.encodeEntry("k", bytes.Repeat([]byte{255}, 4096))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(sealed)
	f.Add(sealed[:encryptedHeader])
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		value, hit, err := v.decodeEntry("k", data)
		if err == nil && hit {
			if len(value) > v.MaxBytes {
				t.Fatal("limit exceeded")
			}
			if _, ok, err := v.decodeEntry("other", data); ok || !errors.Is(err, ErrDecryption) {
				t.Fatal("wrong key accepted")
			}
		}
	})
}

// Independently generated with Ruby Zlib.crc32 and Zlib::Deflate.deflate
// using Grail's original GC1 layout.
func TestOriginalFrames(t *testing.T) {
	t.Parallel()
	old := Typed(SQLite{}, Text[string]{})
	v, err := Typed[string](SQLite{}, nil).WithFormats(1, Format[string]{ID: 0, Codec: Text[string]{}})
	if err != nil {
		t.Fatal(err)
	}
	for frame, want := range map[string]string{
		"47430100352441c2616263":                             "abc",
		"474301017c5597b9789c4b4c1c05a360148c540000f3788410": strings.Repeat("a", 1024),
	} {
		data, err := hex.DecodeString(frame)
		if err != nil {
			t.Fatal(err)
		}
		for _, reader := range []Values[string]{old, v} {
			if got, ok := reader.decode(data); !ok || got != want {
				t.Fatal(ok, len(got))
			}
		}
		if len(want) == 3 {
			encoded, err := old.encode(want)
			if err != nil || !bytes.Equal(encoded, data) {
				t.Fatal(encoded, err)
			}
		}
	}
}

func TestFormatDispatch(t *testing.T) {
	t.Parallel()
	base := Typed(SQLite{}, Text[string]{})
	for _, ids := range [][]uint8{{128}, {0, 128}, {0, 0}, {0, 1, 1}} {
		var readers []Format[string]
		for _, id := range ids[1:] {
			readers = append(readers, Format[string]{ID: id})
		}
		if _, err := base.WithFormats(ids[0], readers...); !errors.Is(err, ErrFormat) {
			t.Fatal(ids, err)
		}
	}
	readers := []Format[string]{{ID: 0, Codec: Text[string]{}}, {ID: 1}}
	v, err := base.WithFormats(127, readers...)
	if err != nil {
		t.Fatal(err)
	}
	readers[0].Codec = JSON[string]{}
	frame, err := base.encode("text")
	if err != nil {
		t.Fatal(err)
	}
	if got, hit := v.decode(frame); !hit || got != "text" {
		t.Fatal(got, hit)
	}
	frame[3] = 127 << 1
	if _, _, unpackErr := v.unpack(frame); !errors.Is(unpackErr, ErrCorrupt) {
		t.Fatal(unpackErr)
	}
	// Valid checksum, invalid JSON. A text decoder would accept this.
	other, err := base.WithFormats(1)
	if err != nil {
		t.Fatal(err)
	}
	frame, err = other.encode("text")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := v.decode(frame); ok {
		t.Fatal("retried another decoder")
	}
	frame[3] = 0
	if _, _, err := v.unpack(frame); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
}
