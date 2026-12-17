package web

import (
	"errors"
	"net/http"
	"strings"
)

// SessionCookie names a browser cookie holding an opaque server-side
// session token. Use the same name in FormProtection.SessionCookie.
type SessionCookie string

func (s SessionCookie) valid() bool {
	name := string(s)
	return name != tokenCookie && !strings.HasPrefix(name, "__") && (&http.Cookie{Name: name}).Valid() == nil
}

// Token returns the untrusted token or "" when absent. Authenticate it
// against the application's session store before granting access.
func (s SessionCookie) Token(r *http.Request) string {
	if !s.valid() {
		return ""
	}
	cookie, err := r.Cookie(HostCookieName(r, string(s)))
	if err != nil {
		return ""
	}
	return cookie.Value
}

// Set stages the new token and discards the old CSRF secret. Pass an
// empty token to sign out. Redirect to a GET after a successful change.
func (s SessionCookie) Set(w HeaderWriter, r *http.Request, token string) error {
	if !s.valid() {
		return errors.New("web: invalid or reserved session cookie name")
	}
	cookie := hostCookie(r, string(s))
	cookie.Value = token
	if token == "" {
		cookie.MaxAge = -1
	}
	if err := writeCookie(w, cookie); err != nil {
		return err
	}
	ResetCSRF(w, r)
	return nil
}

func hostCookie(r *http.Request, name string) *http.Cookie {
	return &http.Cookie{Name: HostCookieName(r, name), Path: "/", HttpOnly: true, Secure: IsHTTPS(r), SameSite: http.SameSiteLaxMode}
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
