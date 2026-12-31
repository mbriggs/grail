package web

import (
	"errors"
	"math"
	"net/http"
	"strings"
	"time"
)

// SessionCookie names a browser cookie holding an opaque server-side
// session token. Use the same name in FormProtection.SessionCookie.
type SessionCookie string

func (s SessionCookie) valid() bool {
	name := string(s)
	return name != tokenCookie && validHostCookieName(name)
}

func validHostCookieName(name string) bool {
	// #nosec G124 -- This validates the name only. No cookie is sent.
	return !strings.HasPrefix(name, "__") && (&http.Cookie{Name: name}).Valid() == nil
}

// Token returns the untrusted token or "" when absent. Authenticate it
// against the application's session store before granting access.
func (s SessionCookie) Token(r *http.Request) string {
	if !s.valid() {
		return ""
	}
	cookie, err := r.Cookie(hostCookieName(r, string(s)))
	if err != nil {
		return ""
	}
	return cookie.Value
}

// Set stages the new token and discards the old CSRF secret. Pass an
// empty token to sign out. Redirect to a GET after a successful change.
func (s SessionCookie) Set(w HeaderWriter, r *http.Request, token string) error {
	return s.SetUntil(w, r, token, time.Time{})
}

// SetUntil is Set for a session that the browser keeps until expiresAt, even if it is closed
// in between. Pass the time at which the session ends on the server. With a zero time the
// browser forgets it when it closes, as with Set.
func (s SessionCookie) SetUntil(w HeaderWriter, r *http.Request, token string, expiresAt time.Time) error {
	if !s.valid() {
		return errors.New("web: invalid or reserved session cookie name")
	}
	// #nosec G124 -- hostCookie applies the session cookie policy for the request scheme.
	cookie := hostCookie(r, string(s))
	cookie.Value = token
	setLifetime(cookie, expiresAt)
	if token == "" {
		cookie.MaxAge = -1
	}
	if err := writeCookie(w, cookie); err != nil {
		return err
	}
	resetCSRF(w, r)
	return nil
}

func hostCookie(r *http.Request, name string) *http.Cookie {
	// #nosec G124 -- TestSessionCookie checks Secure and the host prefix on HTTPS and HTTP.
	return &http.Cookie{Name: hostCookieName(r, name), Path: "/", HttpOnly: true, Secure: IsHTTPS(r), SameSite: http.SameSiteLaxMode}
}

// #nosec G124 -- It changes a cookie that hostCookie made.
func setLifetime(cookie *http.Cookie, expiresAt time.Time) {
	if expiresAt.IsZero() {
		return
	}
	cookie.Expires = expiresAt.UTC()
	// Max-Age survives client clock skew. Round up partial seconds so
	// short lifetimes never turn into session cookies.
	cookie.MaxAge = -1
	if ttl := time.Until(expiresAt); ttl > 0 {
		cookie.MaxAge = int(min(1+(ttl-1)/time.Second, math.MaxInt))
	}
}

func writeCookie(w HeaderWriter, cookie *http.Cookie) error {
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
