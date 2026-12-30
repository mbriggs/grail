// Package webtest exercises an application's HTTP handler in process.
package webtest

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mbriggs/grail/internal/failurehook"
	"github.com/mbriggs/grail/web"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Session sends requests to one handler and keeps cookies between requests.
// Redirects are returned to the test. Use a separate session for each user.
type Session struct {
	t       testing.TB
	handler http.Handler
	jar     *cookiejar.Jar
	origin  *url.URL
	pages   *sync.Map // From each response to the URL that it came from.
}

// New starts an independent session at an origin such as https://shop.example.
func New(t testing.TB, handler http.Handler, origin string) *Session {
	t.Helper()
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RequestURI() != "/" || u.Fragment != "" {
		t.Fatal("webtest: expected HTTP or HTTPS origin")
	}
	return newSession(t, handler, u)
}

// NewSession opens another client for the same test, handler and origin.
// It starts with an empty cookie jar. Signing in or out leaves the other
// client's cookies alone.
func (s *Session) NewSession() *Session {
	return newSession(s.t, s.handler, s.origin)
}

func newSession(t testing.TB, handler http.Handler, origin *url.URL) *Session {
	jar, _ := cookiejar.New(nil)
	return &Session{t, handler, jar, origin, new(sync.Map)}
}

// SetCookie installs a cookie as if received at the root of the application.
func (s *Session) SetCookie(c *http.Cookie) {
	s.jar.SetCookies(s.origin, []*http.Cookie{c})
}

// SetSession installs an existing session token using the application's
// cookie policy. Pass an empty token to sign out. Fetch a fresh form after
// either change because SessionCookie.Set discards the previous CSRF secret.
func (s *Session) SetSession(cookie web.SessionCookie, token string) {
	s.t.Helper()
	r := &http.Request{Method: http.MethodGet, URL: s.origin}
	s.setOrigin(r)
	w := httptest.NewRecorder()
	if err := cookie.Set(w, r, token); err != nil {
		s.t.Fatal(err)
	}
	s.jar.SetCookies(s.origin, w.Result().Cookies())
}

// Cookies returns the cookies this session would send with a request for a path,
// which may include a query. Use them to open a connection outside the session,
// such as a WebSocket. Only names and values are set, as in a request.
func (s *Session) Cookies(path string) []*http.Cookie {
	s.t.Helper()
	target, err := url.ParseRequestURI(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		s.t.Fatalf("webtest: invalid request path %q", path)
	}
	return s.jar.Cookies(s.origin.ResolveReference(target))
}

// Get requests a path, including any query string, and checks the response status.
func (s *Session) Get(path string, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.Do(httptest.NewRequestWithContext(s.t.Context(), "GET", path, nil), status)
}

// GetToken fetches a form page, expects 200 and returns its authenticity
// token. Use Token directly when testing a response you already have.
func (s *Session) GetToken(path string) string {
	s.t.Helper()
	return Token(s.t, s.Get(path, http.StatusOK))
}

// Post submits exactly the supplied form fields, including any authenticity_token.
func (s *Session) Post(path string, fields url.Values, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.Do(Form(s.t, "POST", path, fields), status)
}

// Form builds a URL-encoded request for Session.Do or a handler test.
// Set headers on the returned request before sending it. Supply all fields,
// including any authenticity_token. Repeated values keep their order. A handler called
// directly sees plain HTTP, where it doesn't read the cookies of an HTTPS session. Session.Do
// and Session.Send use the session's own origin.
func Form(t testing.TB, method, path string, fields url.Values) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(fields.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// Cookie returns the one cookie with this name that a response sets, with its
// attributes. A deletion counts and has a negative MaxAge. If the response sets
// the name more than once, the test fails. Read w.Result().Cookies() for that.
func Cookie(t testing.TB, w *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	var found *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name != name {
			continue
		}
		if found != nil {
			t.Fatalf("webtest: response sets cookie %q more than once", name)
		}
		found = c
	}
	if found == nil {
		t.Fatalf("webtest: response does not set cookie %q", name)
	}
	return found
}

// AssertRedirect checks for a redirect to exactly want, including any query
// string. The session checks the expected status without following the redirect.
func AssertRedirect(t testing.TB, response *httptest.ResponseRecorder, want string) {
	t.Helper()
	switch response.Code {
	case 301, 302, 303, 307, 308:
		if locations := response.Result().Header.Values("Location"); len(locations) != 1 || locations[0] != want || want == "" {
			t.Fatalf("webtest: status %d redirects to %q, want %q", response.Code, locations, want)
		}
	default:
		t.Fatalf("webtest: got status %d, want redirect", response.Code)
	}
}

// Send is Do for a test that decides what to make of the status itself, such as one that asks
// every route whether it lets someone in. It keeps the cookies of each response too, so ask a
// route that ends the session last.
func (s *Session) Send(r *http.Request) *httptest.ResponseRecorder {
	s.t.Helper()
	w, _ := s.send(r)
	return w
}

// Do sends a server request made with httptest.NewRequest and an origin-relative
// path. It sets the session's host, TLS state and cookies on the request.
// If the status differs, the test prints the path and what the response says:
// a redirect, alerts, allowed methods or short plain text. If the application
// failed or refused the form, it prints the reason that the response leaves out.
func (s *Session) Do(r *http.Request, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	w, cause := s.send(r)
	if w.Code != status {
		detail := explain(w)
		if cause != nil {
			detail = ": " + cause.Error()
		}
		s.t.Fatalf("%s %s returned %d, want %d%s", r.Method, r.RequestURI, w.Code, status, detail)
	}
	return w
}

// send also returns why the application failed or refused the form.
func (s *Session) send(r *http.Request) (*httptest.ResponseRecorder, error) {
	s.t.Helper()
	if r.URL.IsAbs() || r.URL.Host != "" || !strings.HasPrefix(r.RequestURI, "/") {
		s.t.Fatal("webtest: expected request path")
	}
	target := *s.origin
	target.Path = r.URL.Path
	s.setOrigin(r)
	for _, c := range s.jar.Cookies(&target) {
		r.AddCookie(c)
	}
	var cause atomic.Pointer[error]
	// Keep the pointer. Tests inspect the parsed form on their own request.
	*r = *r.WithContext(failurehook.With(r.Context(), func(err error) { cause.CompareAndSwap(nil, &err) }))
	w := httptest.NewRecorder()
	s.handler.ServeHTTP(w, r)
	s.jar.SetCookies(&target, w.Result().Cookies())
	at := target
	at.RawPath, at.RawQuery = r.URL.RawPath, r.URL.RawQuery
	s.pages.Store(w, &at)
	if err := cause.Load(); err != nil {
		return w, *err
	}
	return w, nil
}

func (s *Session) setOrigin(r *http.Request) {
	r.Host = s.origin.Host
	r.TLS = nil
	if s.origin.Scheme == "https" {
		r.TLS = &tls.ConnectionState{HandshakeComplete: true, Version: tls.VersionTLS12, ServerName: s.origin.Hostname()}
	}
}

func document(t testing.TB, w *httptest.ResponseRecorder) *html.Node {
	t.Helper()
	doc, err := html.Parse(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// Token returns the hidden authenticity_token rendered by Grail. Multiple
// forms may share the same masked value. The response body remains readable.
func Token(t testing.TB, w *httptest.ResponseRecorder) string {
	t.Helper()
	token := formToken(document(t, w))
	if token == "" {
		t.Fatal("webtest: missing, empty or conflicting form tokens")
	}
	return token
}

func formToken(doc *html.Node) string {
	var token string
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.DataAtom != atom.Input || !formInput(n) {
			continue
		}
		var name, kind, value string
		for _, a := range n.Attr {
			switch a.Key {
			case "name":
				name = a.Val
			case "type":
				kind = a.Val
			case "value":
				value = a.Val
			}
		}
		if name != "authenticity_token" || !strings.EqualFold(kind, "hidden") {
			continue
		}
		if value == "" || token != "" && value != token {
			return ""
		}
		token = value
	}
	return token
}

func formInput(input *html.Node) bool {
	for _, a := range input.Attr {
		if a.Key == "disabled" {
			return false
		}
	}
	form := false
	for n := range input.Ancestors() {
		if n.DataAtom == atom.Template {
			return false
		}
		if n.DataAtom == atom.Form {
			form = true
		}
	}
	return form
}

// AssertText checks for a complete text node in the HTML body, ignoring
// surrounding whitespace. It does not evaluate CSS or run scripts.
func AssertText(t testing.TB, w *httptest.ResponseRecorder, want string) {
	t.Helper()
	found, near := findText(document(t, w), want)
	if found {
		return
	}
	hint := ""
	if near != "" {
		hint = fmt.Sprintf(" (found %q)", shorten(near))
	}
	t.Fatalf("webtest: no complete text node in the HTML body matches %q%s", want, hint)
}

// findText also returns the first text that contains want without matching it.
func findText(doc *html.Node, want string) (found bool, near string) {
	for n := range doc.Descendants() {
		if n.Type != html.TextNode || !bodyText(n) {
			continue
		}
		text := strings.TrimSpace(n.Data)
		if text == want {
			return true, ""
		}
		if near == "" && want != "" && strings.Contains(text, want) {
			near = text
		}
	}
	return false, near
}

func bodyText(n *html.Node) bool {
	for parent := range n.Ancestors() {
		if parent.DataAtom == atom.Body {
			return true
		}
		tag := parent.DataAtom
		if tag == atom.Script || tag == atom.Style || tag == atom.Template || tag == atom.Noscript {
			return false
		}
	}
	return false
}
