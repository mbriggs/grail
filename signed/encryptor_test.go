package signed

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
)

// ../rails/activesupport MessageEncryptor with JSON, aes-256-gcm,
// expiry 2099-01-01 UTC and both settings of use_message_serializer_for_metadata.
func TestRailsEncryption(t *testing.T) {
	key, err := DeriveKey(bytes.Repeat([]byte("X"), 64), "test")
	if err != nil || hex.EncodeToString(key) != "db176944d2b9fdcaf605d2fe60b2ea03efff6602d057e2e7d218dcbf6e7fbf5c" {
		t.Fatal(err)
	}
	e, err := NewEncryptor[string]("stream", key)
	if err != nil {
		t.Fatal(err)
	}
	const current = "Q6Gggzu_Je0frbLm05EEI9qQ--vlXuwvBa_GAwBAvuAKMiJVQtXh-ZV_pEj4ccIdxW6L1qLXa6hHfrzVX-fdt74_mfrzAGX3SuN1--UO5kQ0ibQO21g2oY--2xA6qnuGJRIX8RgoW_khmA"
	const nested = "MI6ZMp70n9RZB0CHohPFQBjX0NgC9/rj3buI+99gHz6Bfw3ldCaQHz5+imK2PAkhtUa3bv5/BAEjbqb4z2QkIRPjY9YvFph/naxw07rg3HM4UpN5Hg==--0EL80q+LwOpTSD3V--3kmDiHqyX00Jdgpyf2ozbA=="
	if got, err := e.Decrypt(current); err != nil || got != "rooms" {
		t.Fatal(got, err)
	}
	if _, err := e.Decrypt(nested); !errtree.Exact(err, ErrInvalid) {
		t.Fatal("accepted nested metadata", err)
	}
	if _, err := DeriveKey(key, ""); err == nil {
		t.Fatal("empty salt")
	}
	if _, err := DeriveKey(key[:16], "test"); err == nil {
		t.Fatal("short secret")
	}
}

func TestEncryption(t *testing.T) {
	k, k2 := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	for _, keys := range [][][]byte{nil, {k[:31]}, {append(bytes.Clone(k), 0)}, {k, k}} {
		if _, err := NewEncryptor[string]("scope", keys...); !errtree.Exact(err, ErrEncryptionKey) {
			t.Fatal(err)
		}
	}
	old, _ := NewEncryptor[string]("scope", k)
	both, _ := NewEncryptor[string]("scope", k, k2)
	next, _ := NewEncryptor[string]("scope", k2)
	wrong, _ := NewEncryptor[string]("else", k, k2)
	clear(k)
	clear(k2)
	if fmt.Sprintf("%#v %v", both, *both) != "signed.Encryptor[redacted] signed.Encryptor[redacted]" {
		t.Fatal("redaction")
	}
	const text = "private 旅"
	first, err := old.Encrypt(text, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if got, rotated, err := both.DecryptWithRotation(first); err != nil || !rotated || got != text {
		t.Fatalf("previous encryption key: rotated=%t, value matched=%t, err=%v", rotated, got == text, err)
	}
	if _, err := next.Decrypt(first); !errtree.Exact(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, write := range []func(string, time.Time) (string, error){both.Encrypt, both.EncryptURL} {
		token, err := write(text, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		other, err := write(text, time.Time{})
		if err != nil || token == other {
			t.Fatal("nonce reuse", err)
		}
		if got, rotated, decryptWithRotationErr := next.DecryptWithRotation(token); decryptWithRotationErr != nil || rotated || got != text {
			t.Fatal(got, decryptWithRotationErr)
		}
		if _, decryptErr := wrong.Decrypt(token); !errors.Is(decryptErr, ErrInvalid) {
			t.Fatal("purpose", decryptErr)
		}
		past, err := write(text, time.Unix(1, 0))
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{past, token[:len(token)-1], token + "\n", token[1:]} {
			if _, err := both.Decrypt(bad); !errtree.Exact(err, ErrInvalid) {
				t.Fatal("accepted invalid token")
			}
		}
		for i := range token {
			b := []byte(token)
			b[i] ^= 1
			if _, err := both.Decrypt(string(b)); !errtree.Exact(err, ErrInvalid) {
				t.Fatalf("mutation at %d", i)
			}
		}
	}
	unscoped, _ := NewEncryptor[any]("", k)
	if _, err := unscoped.Encrypt(map[string]int{"_rails": 1}, time.Time{}); err == nil {
		t.Fatal("reserved key")
	}
}

func TestRailsReadsGoEncryption(t *testing.T) {
	lib := testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	e, _ := NewEncryptor[string]("stream", bytes.Repeat([]byte("x"), 32))
	var input strings.Builder
	for _, write := range []func(string, time.Time) (string, error){e.Encrypt, e.EncryptURL} {
		value, err := write("rooms", time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(&input, value)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+lib, "-ractive_support", "-ractive_support/message_encryptor", "-e", `
ActiveSupport::Messages::Metadata.use_message_serializer_for_metadata = true
[false,true].each do |url|
  reader = ActiveSupport::MessageEncryptor.new("x"*32, cipher: "aes-256-gcm", serializer: JSON, url_safe: url)
  abort "bad value" unless reader.decrypt_and_verify(STDIN.readline.chomp, purpose: "stream") == "rooms"
end`)
	cmd.Stdin = strings.NewReader(input.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

func FuzzDecrypt(f *testing.F) {
	key := bytes.Repeat([]byte{1}, 32)
	otherKey := bytes.Repeat([]byte{2}, 32)
	e, err := NewEncryptor[string]("scope", key)
	if err != nil {
		f.Fatal(err)
	}
	wrongPurpose, err := NewEncryptor[string]("other", key)
	if err != nil {
		f.Fatal(err)
	}
	wrongKey, err := NewEncryptor[string]("scope", otherKey)
	if err != nil {
		f.Fatal(err)
	}
	rawEnc, err := NewEncryptor[json.RawMessage]("", key)
	if err != nil {
		f.Fatal(err)
	}
	v, err := e.EncryptURL("sample", time.Time{})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(v)
	f.Add("")
	f.Add(`{"_rails":{"data":"private","pur":"invite"}}`)
	f.Add(`{"_rails":{"data":"expired","exp":"2000-01-01T00:00:00Z"}}`)
	sealRaw := func(payload []byte) string {
		_, aead := rawEnc.keys.Active()
		// #nosec G407 -- The keyring uses NewGCMWithRandomNonce, which requires a nil nonce.
		sealed := aead.Seal(nil, nil, payload, nil)
		end := len(sealed) - tagSize
		enc := base64.RawURLEncoding
		return enc.EncodeToString(sealed[ivSize:end]) + "--" + enc.EncodeToString(sealed[:ivSize]) + "--" + enc.EncodeToString(sealed[end:])
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 16<<10 {
			return
		}
		if _, err := e.Decrypt(s); err == nil {
			if _, err := wrongPurpose.Decrypt(s); !errors.Is(err, ErrInvalid) {
				t.Fatal("accepted token under wrong purpose")
			}
			if _, err := wrongKey.Decrypt(s); !errors.Is(err, ErrInvalid) {
				t.Fatal("accepted token under wrong key")
			}
		}
		// Round-trip valid UTF-8 strings across all three JSON-backed encodings.
		if utf8.ValidString(s) {
			for _, write := range []func(string, time.Time) (string, error){e.Encrypt, e.EncryptURL} {
				tok, err := write(s, time.Time{})
				if err != nil {
					t.Fatal(err)
				}
				got, rotated, err := e.DecryptWithRotation(tok)
				if err != nil || rotated || got != s {
					t.Fatalf("round trip mismatch: got %q rotated=%t err=%v", got, rotated, err)
				}
				if _, err := wrongPurpose.Decrypt(tok); !errors.Is(err, ErrInvalid) {
					t.Fatal("wrong purpose accepted")
				}
				if _, err := wrongKey.Decrypt(tok); !errors.Is(err, ErrInvalid) {
					t.Fatal("wrong key accepted")
				}
			}
		}
		// Encrypt arbitrary bytes inside the harness so mutations reach metadata checks.
		// Leading JSON whitespace cannot alter purpose/expiry enforcement.
		a, errA := rawEnc.Decrypt(sealRaw([]byte(s)))
		b, errB := rawEnc.Decrypt(sealRaw([]byte(" \r\n\t" + s)))
		if (errA == nil) != (errB == nil) || !bytes.Equal(a, b) {
			t.Fatalf("whitespace changed decrypted result: %v vs %v", errA, errB)
		}
	})
}
