// Package signed authenticates and encrypts JSON using Rails message formats.
// Verifier tokens are readable by anyone. Encryptor tokens are confidential.
package signed

import (
	"bytes"
	"crypto"
	"crypto/hmac"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"hash"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/wirejson"
)

// MaxTokenLength bounds token processing across all rotated keys (1 MiB).
const MaxTokenLength = 1 << 20

var ErrTooLarge = errors.New("signed: encoded token exceeds 1 MiB")
var ErrInvalid = errors.New("signed: invalid or expired message")
var ErrKey = errors.New("signed: supply distinct key and digest pairs with at least 32 key bytes")

// SigningKey pairs a verifier secret with one HMAC digest. Zero selects SHA256.
type SigningKey struct {
	Secret []byte `json:"-"`
	Digest crypto.Hash
}

func (SigningKey) String() string     { return "signed.SigningKey[redacted]" }
func (k SigningKey) GoString() string { return k.String() }

type verifierKey struct {
	newHash func() hash.Hash
	SigningKey
}

// Verifier is immutable. Use a different purpose for each kind of value.
// An empty purpose is for unscoped protocols like Turbo with a dedicated key.
type Verifier[T any] struct {
	purpose string
	keys    []verifierKey
}

// New copies keys and uses HMAC-SHA256. The last key signs and all keys verify.
func New[T any](purpose string, keys ...[]byte) (*Verifier[T], error) {
	configs := make([]SigningKey, len(keys))
	for i, key := range keys {
		configs[i].Secret = key
	}
	return NewVerifier[T](purpose, configs...)
}

// NewVerifier copies the supplied pairs. Only the last pair signs new messages.
// The same secret may appear with different digests during a digest rotation.
func NewVerifier[T any](purpose string, keys ...SigningKey) (*Verifier[T], error) {
	if len(keys) == 0 {
		return nil, ErrKey
	}
	v := &Verifier[T]{purpose: purpose}
	for _, key := range keys {
		if len(key.Secret) < 32 {
			return nil, ErrKey
		}
		if key.Digest == 0 {
			key.Digest = crypto.SHA256
		}
		newHash, err := digestFunc(key.Digest)
		if err != nil {
			return nil, err
		}
		for _, prior := range v.keys {
			if key.Digest == prior.Digest && bytes.Equal(key.Secret, prior.Secret) {
				return nil, ErrKey
			}
		}
		key.Secret = bytes.Clone(key.Secret)
		v.keys = append(v.keys, verifierKey{SigningKey: key, newHash: newHash})
	}
	return v, nil
}

func (Verifier[T]) String() string     { return "signed.Verifier[redacted]" }
func (v Verifier[T]) GoString() string { return v.String() }

type metadata struct {
	Data    jsontext.Value `json:"data"`
	Expiry  string         `json:"exp,omitempty"`
	Purpose string         `json:"pur,omitempty"`
}
type envelope struct {
	Rails metadata `json:"_rails"`
}

func (k verifierKey) digest(body string) string {
	h := hmac.New(k.newHash, k.Secret)
	h.Write([]byte(body))
	return hex.EncodeToString(h.Sum(nil))
}

// Sign uses standard padded Base64. A zero expiration gives the token no deadline.
func (v *Verifier[T]) Sign(value T, expiresAt time.Time) (string, error) {
	return v.sign(value, expiresAt, base64.StdEncoding)
}

// SignURL uses unpadded URL-safe Base64.
func (v *Verifier[T]) SignURL(value T, expiresAt time.Time) (string, error) {
	return v.sign(value, expiresAt, base64.RawURLEncoding)
}

func (v *Verifier[T]) sign(value T, expiresAt time.Time, encoding *base64.Encoding) (string, error) {
	if v == nil || len(v.keys) == 0 {
		return "", ErrKey
	}
	data, err := marshal(value, v.purpose, expiresAt)
	if err != nil {
		return "", err
	}
	key := v.keys[len(v.keys)-1]
	size := encoding.EncodedLen(len(data)) + 2 + hex.EncodedLen(key.Digest.Size())
	if size > MaxTokenLength {
		return "", ErrTooLarge
	}
	body := encoding.EncodeToString(data)
	token := body + "--" + key.digest(body)
	assert.Equal(len(token), size, "signed: wrong signature frame size")
	return token, nil
}

func marshal(value any, purpose string, expiresAt time.Time) ([]byte, error) {
	data, err := json.Marshal(value, wirejson.Stored())
	if err != nil {
		return nil, err
	}
	if purpose != "" || !expiresAt.IsZero() {
		m := metadata{Data: data, Purpose: purpose}
		if !expiresAt.IsZero() {
			m.Expiry = expiresAt.UTC().Format("2006-01-02T15:04:05.000Z")
		}
		data, err = json.Marshal(envelope{m}, wirejson.Stored())
		if err != nil {
			return nil, err
		}
	} else if _, ok := reserved(data); ok {
		return nil, errors.New("signed: unscoped value contains reserved _rails metadata")
	}
	return data, nil
}

func reserved(data []byte) (jsontext.Value, bool) {
	data = bytes.TrimLeft(data, " \r\n\t")
	if len(data) == 0 || data[0] != '{' {
		return nil, false
	}
	var object map[string]jsontext.Value
	if json.Unmarshal(data, &object, wirejson.Stored()) != nil {
		return nil, false
	}
	raw, ok := object["_rails"]
	return raw, ok
}

// Verify authenticates the encoded bytes before parsing. Invalid signatures,
// expiration, purpose mismatches and malformed messages all return ErrInvalid.
func (v *Verifier[T]) Verify(token string) (T, error) {
	value, _, err := v.VerifyWithRotation(token)
	return value, err
}

// VerifyAt is Verify with the time from an application's own clock, so that a test can
// move past the deadline.
func (v *Verifier[T]) VerifyAt(token string, now time.Time) (T, error) {
	if now.IsZero() {
		var zero T
		return zero, errNoTime
	}
	value, _, err := v.verify(token, now)
	return value, err
}

// A clock that was never set would accept every expired token.
var errNoTime = errors.New("signed: supply the current time")

// VerifyWithRotation reports whether a valid token used a fallback pair.
// Invalid, expired and wrong-purpose tokens never report a rotation.
func (v *Verifier[T]) VerifyWithRotation(token string) (T, bool, error) {
	return v.verify(token, time.Now())
}

func (v *Verifier[T]) verify(token string, now time.Time) (T, bool, error) {
	var zero T
	// The URL-safe body can contain "--". The hexadecimal MAC cannot.
	if len(token) > MaxTokenLength {
		return zero, false, ErrInvalid
	}
	split := strings.LastIndex(token, "--")
	if v == nil || split < 1 {
		return zero, false, ErrInvalid
	}
	body, mac := token[:split], token[split+2:]
	matched := -1
	for i, key := range v.keys {
		if len(mac) == 2*key.Digest.Size() && hmac.Equal([]byte(key.digest(body)), []byte(mac)) {
			matched = i
		}
	}
	if matched < 0 || strings.ContainsAny(body, "\r\n") {
		return zero, false, ErrInvalid
	}
	data, err := base64.StdEncoding.Strict().DecodeString(body)
	if err != nil {
		data, err = base64.RawURLEncoding.Strict().DecodeString(body)
	}
	if err != nil {
		return zero, false, ErrInvalid
	}
	value, err := unmarshal[T](data, v.purpose, now)
	return value, err == nil && matched != len(v.keys)-1, err
}

func unmarshal[T any](data []byte, purpose string, now time.Time) (T, error) {
	var zero T
	payload, err := unwrapEnvelope(data, purpose, now)
	if err != nil {
		return zero, err
	}
	var value T
	if json.Unmarshal(payload, &value, wirejson.Stored()) != nil {
		return zero, ErrInvalid
	}
	return value, nil
}

func unwrapEnvelope(data []byte, purpose string, now time.Time) ([]byte, error) {
	raw, ok := reserved(data)
	if !ok {
		if purpose != "" {
			return nil, ErrInvalid
		}
		return data, nil
	}
	var m metadata
	if json.Unmarshal(raw, &m, json.RejectUnknownMembers(true)) != nil || len(m.Data) == 0 || m.Purpose != purpose {
		return nil, ErrInvalid
	}
	if m.Expiry != "" {
		deadline, err := time.Parse(time.RFC3339Nano, m.Expiry)
		if err != nil || !now.Before(deadline) {
			return nil, ErrInvalid
		}
	}
	return m.Data, nil
}
