package signed

import (
	"encoding/base64"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/keyring"
)

var ErrEncryptionKey = keyring.ErrKeys

// Encryptor protects JSON with Rails MessageEncryptor's AES-256-GCM format.
type Encryptor[T any] struct {
	purpose string
	keys    keyring.Ring
}

// NewEncryptor accepts distinct 32-byte keys, oldest to newest.
func NewEncryptor[T any](purpose string, keys ...[]byte) (*Encryptor[T], error) {
	ring, err := keyring.New(keys...)
	if err != nil {
		return nil, err
	}
	return &Encryptor[T]{purpose: purpose, keys: ring}, nil
}

func (Encryptor[T]) String() string     { return "signed.Encryptor[redacted]" }
func (e Encryptor[T]) GoString() string { return e.String() }

// Encrypt uses padded Base64. A zero expiration gives the token no deadline.
func (e *Encryptor[T]) Encrypt(value T, expiresAt time.Time) (string, error) {
	return e.encrypt(value, expiresAt, base64.StdEncoding)
}

// EncryptURL uses unpadded URL-safe Base64.
func (e *Encryptor[T]) EncryptURL(value T, expiresAt time.Time) (string, error) {
	return e.encrypt(value, expiresAt, base64.RawURLEncoding)
}

const (
	ivSize  = 12
	tagSize = 16
)

func (e *Encryptor[T]) encrypt(value T, expiresAt time.Time, enc *base64.Encoding) (string, error) {
	if e == nil || e.keys.Empty() {
		return "", ErrEncryptionKey
	}
	data, err := marshal(value, e.purpose, expiresAt)
	if err != nil {
		return "", err
	}
	if enc.EncodedLen(len(data))+enc.EncodedLen(ivSize)+enc.EncodedLen(tagSize)+4 > MaxTokenLength {
		return "", ErrTooLarge
	}
	_, key := e.keys.Active()
	// #nosec G407 -- NewGCMWithRandomNonce prepends the IV. Rails puts it after the ciphertext.
	sealed := key.Seal(nil, nil, data, nil)
	assert.Equal(len(sealed), ivSize+len(data)+tagSize, "signed: unexpected sealed frame size")
	end := len(sealed) - tagSize
	return enc.EncodeToString(sealed[ivSize:end]) + "--" + enc.EncodeToString(sealed[:ivSize]) + "--" + enc.EncodeToString(sealed[end:]), nil
}

// Decrypt authenticates the complete message before parsing its metadata.
func (e *Encryptor[T]) Decrypt(token string) (T, error) {
	value, _, err := e.DecryptWithRotation(token)
	return value, err
}

// DecryptWithRotation reports whether a valid message used a fallback key.
func (e *Encryptor[T]) DecryptWithRotation(token string) (T, bool, error) {
	return e.decrypt(token, time.Now())
}

// DecryptAt is Decrypt with the time from an application's own clock.
func (e *Encryptor[T]) DecryptAt(token string, now time.Time) (T, error) {
	if now.IsZero() {
		var zero T
		return zero, errNoTime
	}
	value, _, err := e.decrypt(token, now)
	return value, err
}

func (e *Encryptor[T]) decrypt(token string, now time.Time) (T, bool, error) {
	var zero T
	if e == nil || len(token) > MaxTokenLength || strings.ContainsAny(token, "\r\n") {
		return zero, false, ErrInvalid
	}
	sealed, err := decodeEnvelope(token)
	if err != nil {
		return zero, false, err
	}
	data, rotated, ok := e.keys.OpenAny(sealed)
	if !ok {
		return zero, false, ErrInvalid
	}
	value, err := unmarshal[T](data, e.purpose, now)
	return value, err == nil && rotated, err
}

func decodeEnvelope(token string) ([]byte, error) {
	enc := base64.RawURLEncoding.Strict()
	if strings.HasSuffix(token, "==") {
		enc = base64.StdEncoding.Strict()
	}
	// URL-safe base64 can itself contain "--". Locate fixed-size fields from the right.
	tag := len(token) - enc.EncodedLen(tagSize)
	iv := tag - 2 - enc.EncodedLen(ivSize)
	if iv <= 2 || token[iv-2:iv] != "--" || token[tag-2:tag] != "--" {
		return nil, ErrInvalid
	}
	sealed, err := enc.DecodeString(token[iv : tag-2])
	if err != nil || len(sealed) != ivSize {
		return nil, ErrInvalid
	}
	sealed, err = enc.AppendDecode(sealed, []byte(token[:iv-2]))
	if err != nil || len(sealed) == ivSize {
		return nil, ErrInvalid
	}
	end := len(sealed)
	sealed, err = enc.AppendDecode(sealed, []byte(token[tag:]))
	if err != nil || len(sealed) != end+tagSize {
		return nil, ErrInvalid
	}
	return sealed, nil
}
