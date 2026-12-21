// Package keyring manages immutable AES-256-GCM key sets for Grail's
// encrypted storage formats. Callers own the wire layout and associated data.
package keyring

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"errors"

	"github.com/mbriggs/grail/internal/assert"
)

var ErrKeys = errors.New("expected distinct 32-byte encryption keys")

type Ring struct {
	keys   map[[16]byte]cipher.AEAD
	active [16]byte
}

// ID identifies a validated 32-byte key in a storage envelope.
func ID(key []byte) [16]byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("grail/keyring/key-id/v1"))
	return [16]byte(mac.Sum(nil)[:16])
}

// New makes the last supplied key active and retains every key for reading.
func New(keys ...[]byte) (Ring, error) {
	if len(keys) == 0 {
		return Ring{}, ErrKeys
	}
	ring := Ring{keys: make(map[[16]byte]cipher.AEAD, len(keys))}
	for _, key := range keys {
		if len(key) != 32 {
			return Ring{}, ErrKeys
		}
		id := ID(key)
		if _, ok := ring.keys[id]; ok {
			return Ring{}, ErrKeys
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return Ring{}, err
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return Ring{}, err
		}
		ring.active = id
		ring.keys[id] = aead
	}
	assert.Equal(len(ring.keys), len(keys), "keyring: missing registered key")
	return ring, nil
}

func (r Ring) Active() ([16]byte, cipher.AEAD) {
	key := r.keys[r.active]
	assert.That(len(r.keys) == 0 || key != nil, "keyring: active key missing")
	return r.active, key
}

func (r Ring) Lookup(id [16]byte) cipher.AEAD { return r.keys[id] }
func (r Ring) Empty() bool                    { return len(r.keys) == 0 }

// OpenAny handles formats without a key ID. Try the current key first.
func (r Ring) OpenAny(sealed []byte) (plaintext []byte, rotated, ok bool) {
	if r.Empty() {
		return nil, false, false
	}
	_, current := r.Active()
	if data, err := current.Open(nil, nil, sealed, nil); err == nil {
		return data, false, true
	}
	for id, key := range r.keys {
		if id == r.active {
			continue
		}
		if data, err := key.Open(nil, nil, sealed, nil); err == nil {
			return data, true, true
		}
	}
	return nil, false, false
}
