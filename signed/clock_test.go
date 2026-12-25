package signed_test

import (
	"crypto"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/signed"
)

func TestSuppliedClock(t *testing.T) {
	t.Parallel()
	key := []byte("0123456789abcdef0123456789abcdef")
	verifier, err := signed.NewVerifier[int]("invite", signed.SigningKey{Secret: key, Digest: crypto.SHA256})
	if err != nil {
		t.Fatal(err)
	}
	encryptor, err := signed.NewEncryptor[int]("invite", key)
	if err != nil {
		t.Fatal(err)
	}
	// Both sides of a deadline that the real clock has long passed.
	deadline := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	for name, use := range map[string]struct {
		write func(int, time.Time) (string, error)
		read  func(string, time.Time) (int, error)
	}{
		"verifier": {verifier.SignURL, verifier.VerifyAt}, "encryptor": {encryptor.EncryptURL, encryptor.DecryptAt},
	} {
		token, err := use.write(7, deadline)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := use.read(token, deadline.Add(-time.Second)); err != nil || got != 7 {
			t.Error(name, got, err)
		}
		if _, err := use.read(token, deadline); !errors.Is(err, signed.ErrInvalid) {
			t.Error(name, "accepted an expired token", err)
		}
		if _, err := use.read(token, time.Time{}); err == nil || errors.Is(err, signed.ErrInvalid) {
			t.Error(name, "hid a clock that was never set", err)
		}
	}
}
