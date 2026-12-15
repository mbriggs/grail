package web

import (
	"errors"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mbriggs/grail/signed"
)

var ErrCookieOverflow = errors.New("web: encrypted cookie exceeds 4096 bytes")

// EncryptedCookie stores a JSON value under one host-only name. The name
// on the wire is part of the authenticated purpose, including __Host- on TLS.
type EncryptedCookie[T any] struct {
	name          string
	plain, secure *signed.Encryptor[T]
}

// NewEncryptedCookie takes distinct AES-256 keys, oldest first.
func NewEncryptedCookie[T any](name string, keys ...[]byte) (*EncryptedCookie[T], error) {
	if (&http.Cookie{Name: name}).Valid() != nil || strings.HasPrefix(name, "__") {
		return nil, errors.New("web: invalid or reserved cookie name")
	}
	plain, err := signed.NewEncryptor[T]("cookie."+name, keys...)
	if err != nil {
		return nil, err
	}
	secure, err := signed.NewEncryptor[T]("cookie.__Host-"+name, keys...)
	if err != nil {
		return nil, err
	}
	return &EncryptedCookie[T]{name, plain, secure}, nil
}

func (c *EncryptedCookie[T]) codec(r *http.Request) *signed.Encryptor[T] {
	if IsHTTPS(r) {
		return c.secure
	}
	return c.plain
}

func (c *EncryptedCookie[T]) cookie(r *http.Request) *http.Cookie {
	return &http.Cookie{Name: HostCookieName(r, c.name), Path: "/", HttpOnly: true, Secure: IsHTTPS(r), SameSite: http.SameSiteLaxMode}
}

// Set enforces the deadline both in the browser and in the encrypted value.
// Zero creates a session cookie without an authenticated deadline.
func (c *EncryptedCookie[T]) Set(w HeaderWriter, r *http.Request, value T, expiresAt time.Time) error {
	token, err := c.codec(r).EncryptLegacy(value, expiresAt)
	if err != nil {
		return err
	}
	cookie := c.cookie(r)
	cookie.Value = url.QueryEscape(token)
	cookie.Expires = expiresAt.UTC()
	if !expiresAt.IsZero() {
		// Max-Age survives client clock skew. Round up partial seconds so
		// short lifetimes never turn into session cookies.
		cookie.MaxAge = -1
		if ttl := time.Until(expiresAt); ttl > 0 {
			cookie.MaxAge = int(min(1+(ttl-1)/time.Second, math.MaxInt))
		}
	}
	if err := cookie.Valid(); err != nil {
		return err
	}
	encoded := cookie.String()
	if len(encoded) > 4096 {
		return ErrCookieOverflow
	}
	w.Header().Add("Set-Cookie", encoded)
	return nil
}

// Get returns http.ErrNoCookie for absent, expired or invalid values.
func (c *EncryptedCookie[T]) Get(r *http.Request) (T, error) {
	value, _, err := c.GetWithRotation(r)
	return value, err
}

// GetWithRotation reports a valid cookie read using a fallback key.
// Reissue with Set and the application's intended deadline when appropriate.
func (c *EncryptedCookie[T]) GetWithRotation(r *http.Request) (T, bool, error) {
	var zero T
	cookie, err := r.Cookie(HostCookieName(r, c.name))
	if err != nil || len(cookie.Value) > 4096 {
		return zero, false, http.ErrNoCookie
	}
	token, err := url.PathUnescape(cookie.Value)
	if err != nil {
		return zero, false, http.ErrNoCookie
	}
	value, rotated, err := c.codec(r).DecryptWithRotation(token)
	if err != nil {
		return zero, false, http.ErrNoCookie
	}
	return value, rotated, nil
}

func (c *EncryptedCookie[T]) Delete(w HeaderWriter, r *http.Request) {
	cookie := c.cookie(r)
	cookie.MaxAge = -1
	w.Header().Add("Set-Cookie", cookie.String())
}

// Take expires a presented cookie in the response. As with any client-side
// flash, another request can replay the value until its authenticated deadline.
func (c *EncryptedCookie[T]) Take(w HeaderWriter, r *http.Request) (T, error) {
	if _, err := r.Cookie(HostCookieName(r, c.name)); err == nil {
		c.Delete(w, r)
	}
	return c.Get(r)
}
