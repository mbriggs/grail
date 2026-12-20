package signed

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestOversizedTokensRejectedBeforeKeyProcessing(t *testing.T) {
	// Nil key functions make any attempt to authenticate the body panic.
	v := &Verifier[string]{keys: []verifierKey{{}}}
	token := strings.Repeat("a", MaxTokenLength+1) + "--" + strings.Repeat("0", 64)
	if _, _, err := v.VerifyWithRotation(token); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	e := &Encryptor[string]{}
	if _, _, err := e.DecryptWithRotation(token); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestWritersRejectUnreadableTokens(t *testing.T) {
	key := make([]byte, 32)
	v, err := New[string]("test", key)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewEncryptor[string]("test", key)
	if err != nil {
		t.Fatal(err)
	}
	for _, write := range []func(string, time.Time) (string, error){v.Sign, v.SignURL, e.Encrypt, e.EncryptURL, e.EncryptLegacy} {
		if token, err := write(strings.Repeat("x", MaxTokenLength), time.Time{}); !errors.Is(err, ErrTooLarge) || token != "" {
			t.Fatal(len(token), err)
		}
	}
}
