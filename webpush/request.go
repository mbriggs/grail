// Package webpush encrypts, signs and delivers Web Push notifications. Applications own
// the endpoint policy and subscription lifecycle.
package webpush

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Sender holds a VAPID signing identity. It is safe for concurrent use.
type Sender struct {
	connections     connections
	key             *ecdsa.PrivateKey
	public, contact string
}

var encoding = base64.RawURLEncoding.Strict()

// New accepts an unpadded base64url P-256 private scalar and an HTTPS or
// mailto contact URI for the operator (RFC 8292).
func New(private, contact string) (*Sender, error) {
	raw, err := encoding.DecodeString(private)
	if err != nil {
		return nil, errors.New("webpush: invalid private key encoding")
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, errors.New("webpush: invalid private key")
	}
	u, err := url.Parse(contact)
	if err != nil || u.User != nil || !(u.Scheme == "https" && u.Hostname() != "" || u.Scheme == "mailto" && strings.Contains(u.Opaque, "@")) {
		return nil, errors.New("webpush: invalid contact URI")
	}
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &Sender{key: key, public: encoding.EncodeToString(pub), contact: contact, connections: connections{dial: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}}, nil
}

// PublicKey is the applicationServerKey for PushManager.subscribe.
func (s *Sender) PublicKey() string { return s.public }

// Request returns a POST with a four-week TTL. Set TTL and Urgency on
// the request as needed. Validate the destination before dialing, disable
// redirects and keep the endpoint and Authorization header out of logs.
func (s *Sender) Request(ctx context.Context, endpoint, p256dh, auth string, payload []byte) (*http.Request, error) {
	if s == nil || s.key == nil {
		return nil, errors.New("webpush: missing signing key")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Contains(endpoint, "#") {
		return nil, errors.New("webpush: invalid endpoint")
	}
	body, err := encrypt(p256dh, auth, payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("webpush: invalid request")
	}
	origin := "https://" + strings.TrimSuffix(strings.ToLower(u.Host), ":443")
	token, err := s.authorization(origin)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", token)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "2419200")
	return req, nil
}

func (s *Sender) authorization(origin string) (string, error) {
	claims, err := json.Marshal(map[string]any{"aud": origin, "exp": time.Now().Add(12 * time.Hour).Unix(), "sub": s.contact})
	if err != nil {
		return "", err
	}
	token := encoding.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + encoding.EncodeToString(claims)
	hash := sha256.Sum256([]byte(token))
	r, t, err := ecdsa.Sign(rand.Reader, s.key, hash[:])
	if err != nil {
		return "", err
	}
	var signature [64]byte
	r.FillBytes(signature[:32])
	t.FillBytes(signature[32:])
	return "vapid t=" + token + "." + encoding.EncodeToString(signature[:]) + ", k=" + s.public, nil
}
