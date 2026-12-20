package keyring

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"
)

func TestKeyIdentifiers(t *testing.T) {
	secret := bytes.Repeat([]byte{1}, 32)
	ring, err := New(secret)
	if err != nil {
		t.Fatal(err)
	}
	id, key := ring.Active()
	sum := sha256.Sum256(secret)
	oldID := [16]byte(sum[:16])
	if id == oldID || ring.Lookup(oldID) != nil {
		t.Fatal("accepted obsolete ID")
	}
	if ring.Lookup(id) != key {
		t.Fatal("active key unavailable")
	}
	if _, err := New(secret, secret); !errors.Is(err, ErrKeys) {
		t.Fatalf("duplicate accepted: %v", err)
	}
}
