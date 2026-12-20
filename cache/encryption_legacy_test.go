package cache

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"
)

func TestEncryptedLegacyReadAndNewFormat(t *testing.T) {
	master := bytes.Repeat([]byte{7}, 32)
	ring, err := NewKeyring(master)
	if err != nil {
		t.Fatal(err)
	}
	v := Typed(SQLite{}, Text[string]{})
	frame, err := v.encode("legacy")
	if err != nil {
		t.Fatal(err)
	}
	_, oldCipher := ring.ring.Active()
	sum := sha256.Sum256(master)
	header := make([]byte, encryptedHeader)
	copy(header, encryptedSignature)
	copy(header[len(encryptedSignature):keyEnd], sum[:16])
	//nolint:gosec // NewGCMWithRandomNonce requires an empty nonce.
	old := oldCipher.Seal(header, nil, frame, associatedData(header, "ns", "key"))
	got, err := ring.open("ns", "key", version{}, old)
	if err != nil || !bytes.Equal(got, frame) {
		t.Fatalf("legacy read: %v", err)
	}
	mixed, err := ring.WithLegacyWrites().seal("ns", "key", version{}, frame)
	if err != nil || !bytes.Equal(mixed[:encryptedHeader], header) {
		t.Fatalf("incompatible legacy header: %v", err)
	}
	got, err = oldCipher.Open(nil, nil, mixed[encryptedHeader:], associatedData(header, "ns", "key"))
	if err != nil || !bytes.Equal(got, frame) {
		t.Fatalf("prior reader: %v", err)
	}
	fresh, err := ring.seal("ns", "key", version{}, frame)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(fresh, []byte(encryptedSignatureV2)) {
		t.Fatal("legacy writer")
	}
	got, err = ring.open("ns", "key", version{}, fresh)
	if err != nil || !bytes.Equal(got, frame) {
		t.Fatalf("new read: %v", err)
	}
	fresh[encryptedHeader] ^= 1
	if _, err := ring.open("ns", "key", version{}, fresh); !errors.Is(err, ErrDecryption) {
		t.Fatalf("salt tampering: %v", err)
	}
}
