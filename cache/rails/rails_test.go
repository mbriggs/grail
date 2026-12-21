package rails_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/cache/rails"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const compressedRails = "001182000010c0ec4fdc4100000000789c4b4c4a4e1c45c42100884d72d9"

func TestRailsStrings(t *testing.T) {
	t.Parallel()
	data, err := hex.DecodeString(compressedRails)
	check(t, err)
	got, err := rails.DecodeString(data, 300)
	check(t, err)
	if string(got.Payload) != strings.Repeat("abc", 100) || got.Version == nil || *got.Version != "" || got.ExpiresAt.UnixMicro() != 1900000000250000 {
		t.Fatal(got)
	}
	if _, err := rails.DecodeString(data, 299); !errors.Is(err, cache.ErrTooLarge) {
		t.Fatal(err)
	}
	for i := range data {
		if _, err := rails.DecodeString(data[:i], 300); !errors.Is(err, cache.ErrCorrupt) {
			t.Fatalf("prefix of %d bytes: %v", i, err)
		}
	}
	for _, i := range []int{15, len(data) - 1} {
		broken := bytes.Clone(data)
		broken[i] ^= 1
		if _, err := rails.DecodeString(broken, 300); !errors.Is(err, cache.ErrCorrupt) {
			t.Fatalf("corruption at %d: %v", i, err)
		}
	}
	if _, err := rails.DecodeString(append(data, 0), 300); !errors.Is(err, cache.ErrCorrupt) {
		t.Fatal(err)
	}
	for _, object := range []string{"001101000000000000f0bfffffffff0408692f", "001102000000000000f0bf1d000000040849220676063a0d656e636f64696e67220f49534f2d383835392d3178"} {
		b, err := hex.DecodeString(object)
		check(t, err)
		if _, err := rails.DecodeString(b, 300); !errors.Is(err, cache.ErrUnknownFormat) {
			t.Fatal(err)
		}
	}
}
