package keyring

import (
	"bytes"
	"testing"
)

func FuzzRotation(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		a := make([]byte, 32)
		b := bytes.Repeat([]byte{1}, 32)
		old, err := New(a)
		if err != nil {
			t.Fatal(err)
		}
		_, key := old.Active()
		ring, err := New(a, b)
		if err != nil {
			t.Fatal(err)
		}
		//nolint:gosec // NewGCMWithRandomNonce requires an empty nonce.
		data, rotated, ok := ring.OpenAny(key.Seal(nil, nil, []byte(s), nil))
		if !ok || !rotated || string(data) != s {
			t.Fatal("rotation lost data")
		}
	})
}
