package cache

import (
	"bytes"
	"errors"
	"testing"
)

func TestEncryptedEntryFormat(t *testing.T) {
	master := bytes.Repeat([]byte{7}, 32)
	ring, err := NewKeyring(master)
	if err != nil {
		t.Fatal(err)
	}
	v := Typed(SQLite{}, Text[string]{})
	frame, err := v.encode("example")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := ring.seal("ns", "key", version{}, frame)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(fresh, []byte("GE\x02")) {
		t.Fatal("wrong envelope")
	}
	got, err := ring.open("ns", "key", version{}, fresh)
	if err != nil || !bytes.Equal(got, frame) {
		t.Fatalf("new read: %v", err)
	}
	old := bytes.Clone(fresh)
	old[2] = 1
	if _, err := ring.open("ns", "key", version{}, old); !errors.Is(err, ErrDecryption) {
		t.Fatal(err)
	}
	fresh[encryptedHeader] ^= 1
	if _, err := ring.open("ns", "key", version{}, fresh); !errors.Is(err, ErrDecryption) {
		t.Fatalf("salt tampering: %v", err)
	}
}
