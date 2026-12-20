package keyring

import (
	"bytes"
	"testing"
)

func TestReadAfterRotation(t *testing.T) {
	old := make([]byte, 32)
	next := bytes.Repeat([]byte{1}, 32)
	r, err := New(old)
	if err != nil {
		t.Fatal(err)
	}
	_, a := r.Active()
	//nolint:gosec // NewGCMWithRandomNonce requires an empty nonce.
	sealed := a.Seal(nil, nil, []byte("v1"), nil)
	ring, err := New(old, next)
	if err != nil {
		t.Fatal(err)
	}
	got, rotated, ok := ring.OpenAny(sealed)
	if !ok || !rotated || string(got) != "v1" {
		t.Fatal(got, rotated, ok)
	}
}
