// Package keyring manages immutable AES-256-GCM key sets for Grail's
// encrypted storage formats. Callers own the wire layout and associated data.
package keyring

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
)

var ErrKeys = errors.New("expected distinct 32-byte encryption keys")

type Ring struct {
	active, legacyActive [16]byte
	keys                 map[[16]byte]cipher.AEAD
	legacy               map[[16]byte]cipher.AEAD
}

// New makes the last supplied key active and retains every key for reading.
func New(keys ...[]byte) (Ring, error) {
	if len(keys) == 0 {
		return Ring{}, ErrKeys
	}
	ring := Ring{keys: make(map[[16]byte]cipher.AEAD, len(keys)), legacy: make(map[[16]byte]cipher.AEAD, len(keys))}
	for _, key := range keys {
		if len(key) != 32 {
			return Ring{}, ErrKeys
		}
		sum := sha256.Sum256(key)
		legacyID := [16]byte(sum[:16])
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte("grail/keyring/key-id/v1"))
		id := [16]byte(mac.Sum(nil)[:16])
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
		ring.legacyActive = legacyID
		ring.keys[id] = aead
		ring.legacy[legacyID] = aead
	}
	return ring, nil
}

func (r Ring) Active() ([16]byte, cipher.AEAD) { return r.active, r.keys[r.active] }

// LegacyActive supports rolling deployments with readers using SHA-256 IDs.
func (r Ring) LegacyActive() ([16]byte, cipher.AEAD) { return r.legacyActive, r.keys[r.active] }

// Lookup accepts current IDs and the SHA-256 IDs used by older wire formats.
func (r Ring) Lookup(id [16]byte) cipher.AEAD {
	if key := r.keys[id]; key != nil {
		return key
	}
	return r.legacy[id]
}
func (r Ring) Empty() bool { return len(r.keys) == 0 }

// OpenAny handles formats without a key ID. Try the current key first.
func (r Ring) OpenAny(sealed []byte) (plaintext []byte, rotated, ok bool) {
	if r.Empty() {
		return nil, false, false
	}
	if data, err := r.keys[r.active].Open(nil, nil, sealed, nil); err == nil {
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
