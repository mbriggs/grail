package keyring

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"
)

func TestLegacyIDReadsAfterIDMigration(t *testing.T) {
	secret := bytes.Repeat([]byte{1}, 32)
	ring, err := New(secret)
	if err != nil {
		t.Fatal(err)
	}
	id, key := ring.Active()
	sum := sha256.Sum256(secret)
	oldID := [16]byte(sum[:16])
	if id == oldID {
		t.Fatal("new writes expose legacy key digest")
	}
	//nolint:gosec // NewGCMWithRandomNonce requires an empty nonce.
	sealed := key.Seal(nil, nil, []byte("persisted"), nil)
	for _, lookup := range [][16]byte{id, oldID} {
		reader := ring.Lookup(lookup)
		if reader == nil {
			t.Fatal("key ID unavailable")
		}
		plain, err := reader.Open(nil, nil, sealed, nil)
		if err != nil || string(plain) != "persisted" {
			t.Fatalf("legacy read: %q %v", plain, err)
		}
	}
	if _, err := New(secret, secret); !errors.Is(err, ErrKeys) {
		t.Fatalf("duplicate accepted: %v", err)
	}
}
