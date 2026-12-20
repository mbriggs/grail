package testcases

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Corpus checks raw fixtures without Go fuzz encoding. Limit the allocation
// before decoding, and reject an empty glob so renames cannot disable a suite.
func Corpus(t *testing.T, pattern string, limit int64, check func(*testing.T, []byte)) {
	t.Helper()
	paths, err := filepath.Glob(pattern)
	if err != nil || len(paths) == 0 {
		t.Fatalf("corpus %q: %v (%d entries)", pattern, err, len(paths))
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			file, err := os.Open(path) //nolint:gosec // The caller selects a checked-in test fixture.
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if closeErr := file.Close(); closeErr != nil {
					t.Error(closeErr)
				}
			}()
			data, err := io.ReadAll(io.LimitReader(file, limit+1))
			if err != nil {
				t.Fatal(err)
			}
			Bound(t, int64(len(data)), limit)
			check(t, data)
		})
	}
}

// Bound reports excessive output without printing the entire payload.
func Bound(t testing.TB, size, limit int64) {
	t.Helper()
	if size > limit {
		t.Fatalf("got %d bytes, limit %d", size, limit)
	}
}

// RoundTrip checks the comparable representation of a successful decode
// after re-encoding. Callers choose the fields with stable wire semantics.
func RoundTrip[T comparable](t testing.TB, want, got T, err error) {
	t.Helper()
	if err != nil || got != want {
		t.Fatalf("round trip changed %#v to %#v: %v", want, got, err)
	}
}
