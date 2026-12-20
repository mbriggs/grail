package webpush

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// ErrSubscription indicates an unusable browser key or authentication secret.
var ErrSubscription = errors.New("webpush: invalid subscription keys")

func encrypt(p256dh, auth string, payload []byte) ([]byte, error) {
	// One 4096-byte body includes the header, delimiter and GCM tag.
	if len(payload) > 4096-86-1-16 {
		return nil, errors.New("webpush: payload too large")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(p256dh, "="))
	if err != nil {
		return nil, ErrSubscription
	}
	client, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, ErrSubscription
	}
	secret, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(auth, "="))
	if err != nil || len(secret) != 16 {
		return nil, ErrSubscription
	}
	server, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var salt [16]byte
	rand.Read(salt[:])
	return seal(server, client, secret, salt, payload)
}

// RFC 8291 sections 3 and 4. The ephemeral agreement key is independent
// of the long-lived VAPID signing key.
func seal(server *ecdh.PrivateKey, client *ecdh.PublicKey, auth []byte, salt [16]byte, payload []byte) ([]byte, error) {
	shared, err := server.ECDH(client)
	if err != nil {
		return nil, err
	}
	pub := server.PublicKey().Bytes()
	info := "WebPush: info\x00" + string(client.Bytes()) + string(pub)
	ikm, err := hkdf.Key(sha256.New, shared, auth, info, 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt[:], "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt[:], "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	header := append(salt[:], 0, 0, 16, 0, byte(len(pub)))
	header = append(header, pub...)
	return gcm.Seal(header, nonce, append(payload[:len(payload):len(payload)], 2), nil), nil
}
