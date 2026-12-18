package webpush

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
)

// GenerateKey creates a VAPID identity. Give public to the browser and
// keep private in the worker's secret store for New.
func GenerateKey() (public, private string, err error) {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return encoding.EncodeToString(key.PublicKey().Bytes()), encoding.EncodeToString(key.Bytes()), nil
}

// ParsePublicKey validates a P-256 application server key and returns its
// unpadded base64url form for browser registration and comparison with Sender.PublicKey.
func ParsePublicKey(public string) (string, error) {
	raw, err := decodeKey(public)
	if err != nil {
		return "", errors.New("webpush: invalid public key encoding")
	}
	if _, err := ecdh.P256().NewPublicKey(raw); err != nil {
		return "", errors.New("webpush: invalid public key point")
	}
	return encoding.EncodeToString(raw), nil
}

func decodeKey(key string) ([]byte, error) {
	if strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("webpush: unexpected newline")
	}
	if strings.HasSuffix(key, "=") {
		return base64.URLEncoding.Strict().DecodeString(key)
	}
	return encoding.DecodeString(key)
}
