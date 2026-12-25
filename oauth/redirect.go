package oauth

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ErrRedirect means that a client can't have codes sent where it asked.
var ErrRedirect = errors.New("each redirect URI must be https, or http on localhost, 127.0.0.1 or [::1], at most 500 characters, without a code, error, iss or state of its own")

const (
	maxRedirects = 10
	maxRedirect  = 500
)

// plainHost keeps out a name that a browser would read differently than it looks.
var plainHost = regexp.MustCompile(`\A(?:[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?\.)*[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?\z`)

func parseRedirect(raw string) (*url.URL, error) {
	if len(raw) > maxRedirect || strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' }) || strings.ContainsAny(raw, `#\`) {
		return nil, ErrRedirect
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || !plainPort(u) {
		return nil, ErrRedirect
	}
	// These are what the answer adds. A client's own could be mistaken for them.
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || slices.ContainsFunc([]string{"code", "error", "error_description", "iss", "state"}, query.Has) {
		return nil, ErrRedirect
	}
	if !loopback(u) && (u.Scheme != "https" || !plainHost.MatchString(u.Hostname())) {
		return nil, ErrRedirect
	}
	return u, nil
}

func plainPort(u *url.URL) bool {
	if u.Port() == "" {
		return !strings.HasSuffix(u.Host, ":")
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port > 0 && port < 1<<16
}

// loopback reports whether an address is a program on the user's own computer.
func loopback(u *url.URL) bool {
	return u.Scheme == "http" && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, strings.ToLower(u.Hostname()))
}

// sameRedirect ignores only the port, and only on the user's own computer, where a
// program listens on whichever is free.
func sameRedirect(registered, asked *url.URL) bool {
	if registered.String() == asked.String() {
		return true
	}
	return loopback(registered) && loopback(asked) && withoutPort(registered) == withoutPort(asked)
}

func withoutPort(u *url.URL) string {
	plain := *u
	plain.Host = strings.ToLower(u.Hostname())
	return plain.String()
}

func hostOf(u *url.URL) string {
	if port := u.Port(); port != "" && port != "443" && !loopback(u) {
		return net.JoinHostPort(u.Hostname(), port)
	}
	return u.Hostname()
}

// Answer is where to send a user's browser, with the result for the client.
type Answer string

// Respond sends the browser there. It is a web.Response.
func (a Answer) Respond(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Location", string(a))
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusSeeOther)
	return nil
}

// answer adds fields to a redirect, and leaves its own query as it was. Issuer tells a client that uses several servers
// which one answered.
func (s *Server) answer(redirect *url.URL, state string, fields url.Values) Answer {
	fields.Set("iss", s.settings.Issuer)
	if state != "" {
		fields.Set("state", state)
	}
	to := *redirect
	if to.RawQuery != "" {
		to.RawQuery += "&"
	}
	to.RawQuery += fields.Encode()
	return Answer(to.String())
}
