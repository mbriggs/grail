package signed

import (
	"strings"
	"testing"
)

func TestOversizedTokensRejectedBeforeKeyProcessing(t *testing.T) {
	// Nil key functions make any attempt to authenticate the body panic.
	v := &Verifier[string]{keys: []verifierKey{{}}}
	token := strings.Repeat("a", MaxTokenLength+1) + "--" + strings.Repeat("0", 64)
	if _, _, err := v.VerifyWithRotation(token); err != ErrInvalid {
		t.Fatal(err)
	}
	e := &Encryptor[string]{}
	if _, _, err := e.DecryptWithRotation(token); err != ErrInvalid {
		t.Fatal(err)
	}
}
