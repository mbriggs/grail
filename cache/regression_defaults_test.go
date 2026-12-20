package cache

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestEncryptedDisablesCompression(t *testing.T) {
	ring, err := NewKeyring(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	v := Typed(SQLite{}, Text[string]{})
	input := strings.Repeat("secret", 1024)
	old, err := v.encode(input)
	if err != nil {
		t.Fatal(err)
	}
	v = v.Encrypted(ring)
	frame, err := v.encode(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(frame) != headerSize+len(input) {
		t.Fatal("encrypted view compressed plaintext")
	}
	if got, err := v.decodeValue(old); err != nil || got != input {
		t.Fatal("old compressed reads", err)
	}
}

func TestCorruptCompressedFrame(t *testing.T) {
	v := Typed(SQLite{}, Text[string]{})
	frame, err := v.encode(strings.Repeat("x", 2048))
	if err != nil {
		t.Fatal(err)
	}
	frame[headerSize] = 0
	if _, err := v.decodeValue(frame); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v", err)
	}
}

func TestMemoryDeleteMatchedExpiredAndNil(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewMemory[string](4096)
		m.Set("expired", "x", time.Second)
		m.Set("live", "y", 0)
		time.Sleep(2 * time.Second)
		if n := m.DeleteMatched(nil); n != 0 {
			t.Fatal(n)
		}
		if n := m.DeleteMatched(func(string) bool { return true }); n != 1 {
			t.Fatal(n)
		}
	})
}
