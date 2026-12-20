package webpush

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

const (
	privateKey = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	browserKey = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	authKey    = "BTBZMqHH6r4Tts7J_aSIgg"
)

func decode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := encoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// RFC 8291 Appendix A, including every byte of the record header.
func TestWebPushVector(t *testing.T) {
	server, err := ecdh.P256().NewPrivateKey(decode(t, privateKey))
	if err != nil {
		t.Fatal(err)
	}
	client, err := ecdh.P256().NewPublicKey(decode(t, browserKey))
	if err != nil {
		t.Fatal(err)
	}
	data, err := seal(server, client, decode(t, authKey), [16]byte(decode(t, "DGv6ra1nlYgDCS1FRnbzlw")), []byte("When I grow up, I want to be a watermelon"))
	if err != nil {
		t.Fatal(err)
	}
	header := decode(t, "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8")
	ciphertext := decode(t, "8pfeW0KbunFT06SuDKoJH9Ql87S1QUrdirN6GcG7sFz1y1sqLgVi1VhjVkHsUoEsbI_0LpXMuGvnzQ")
	if !bytes.Equal(data, append(header, ciphertext...)) {
		t.Fatal("record differs from RFC 8291")
	}
}

func TestSignedRequest(t *testing.T) {
	const contact = "mailto:ops@example.org"
	s, err := New(privateKey, contact)
	if err != nil {
		t.Fatal(err)
	}
	const endpoint = "https://Push.Example.org:443/device?secret"
	var last []byte
	for range 2 {
		req, err := s.request(t.Context(), endpoint, browserKey, authKey, make([]byte, 3993))
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(req.Body)
		testcases.Close(t, req.Body)
		if err != nil || len(data) != 4096 || bytes.Equal(data, last) || bytes.Equal(data[21:86], decode(t, s.PublicKey())) {
			t.Fatal("bad encrypted record", err)
		}
		last = data
		token, key, ok := strings.Cut(req.Header.Get("Authorization"), ", k=")
		if !ok || key != s.PublicKey() || !strings.HasPrefix(token, "vapid t=") {
			t.Fatal("authorization")
		}
		parts := strings.Split(strings.TrimPrefix(token, "vapid t="), ".")
		if len(parts) != 3 || string(decode(t, parts[0])) != `{"typ":"JWT","alg":"ES256"}` {
			t.Fatal("JWT header")
		}
		var claims struct {
			Sub, Aud string
			Exp      int64
		}
		if err := json.Unmarshal(decode(t, parts[1]), &claims); err != nil || claims.Sub != contact || claims.Aud != "https://push.example.org" || claims.Exp <= time.Now().Unix() || claims.Exp > time.Now().Add(24*time.Hour).Unix() {
			t.Fatal("claims", claims, err)
		}
		digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		sig := decode(t, parts[2])
		if len(sig) != 64 || !ecdsa.Verify(&s.key.PublicKey, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			t.Fatal("invalid signature")
		}
	}
	if _, err := s.request(t.Context(), endpoint, browserKey, authKey, make([]byte, 3994)); err == nil {
		t.Fatal("oversize")
	}
	for _, p := range [][2]string{{"!", authKey}, {"AA", authKey}, {browserKey, "AA"}} {
		if _, err := s.request(t.Context(), endpoint, p[0], p[1], nil); !errors.Is(err, ErrSubscription) {
			t.Fatal(err)
		}
	}
}

func TestInvalidPushInputs(t *testing.T) {
	other, keyErr := ecdh.P384().GenerateKey(rand.Reader)
	if keyErr != nil {
		t.Fatal(keyErr)
	}
	if data, sealErr := seal(other, other.PublicKey(), make([]byte, 16), [16]byte{}, nil); !errors.Is(sealErr, ErrSubscription) || data != nil {
		t.Fatalf("unexpected curve produced %d bytes and error %v", len(data), sealErr)
	}
	const contact = "mailto:ops@example.org"
	for _, pair := range [][2]string{{"!", contact}, {"AA", contact}, {privateKey, ""}, {privateKey, "http://app.example.org"}, {privateKey, "https://secret@example.org"}} {
		if _, err := New(pair[0], pair[1]); err == nil {
			t.Fatal("invalid identity accepted")
		}
	}
	s, err := New(privateKey, contact)
	if err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"%", "https:///secret", "http://example.org/secret", "https://user@example.org/secret", "https://example.org/#secret"} {
		if _, err := s.request(t.Context(), endpoint, browserKey, authKey, nil); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid endpoint accepted or leaked")
		}
	}
	if _, err := (&Sender{}).request(t.Context(), "https://example.org", browserKey, authKey, nil); err == nil {
		t.Fatal("zero sender")
	}
}

func BenchmarkPushRequest(b *testing.B) {
	s, err := New(privateKey, "mailto:ops@example.org")
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		want      error
		name, key string
	}{{name: "preview", key: browserKey, want: nil}, {name: "invalid", key: "AA", want: ErrSubscription}} {
		b.Run(tc.name, func(b *testing.B) {
			payload := bytes.Repeat([]byte("a"), 300)
			b.ReportAllocs()
			for b.Loop() {
				req, err := s.request(b.Context(), "https://example.org/device", tc.key, authKey, payload)
				if !errors.Is(err, tc.want) {
					b.Fatal(err)
				}
				if err == nil {
					if req.ContentLength != 403 {
						b.Fatal(req.ContentLength)
					}
					testcases.Close(b, req.Body)
				}
			}
		})
	}
}

// Browsers may serialize subscription keys using padded base64url.
func TestPaddedSubscriptionKeys(t *testing.T) {
	for _, keys := range [][2]string{{browserKey, authKey}, {browserKey + "=", authKey + "=="}} {
		body, err := encrypt(keys[0], keys[1], []byte("hello"))
		if err != nil || len(body) != 108 {
			t.Fatalf("encrypted body len=%d error=%v", len(body), err)
		}
	}
}
