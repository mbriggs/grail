// Package deverror carries the cause of a failed request from an app to the
// development server in front of it. The server knows who sent the request,
// so it decides whether to show the cause. The app sends it only when the
// request carries the token the server created for this run.
package deverror

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json/v2"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

const (
	// Env names the token in the app's environment.
	Env = "GRAIL_DEV_ERRORS"
	// Token is the request header that asks for a cause.
	Token = "Grail-Dev-Token" // #nosec G101 -- A header name. Each run creates its own value.
	// Header is the response header that carries one.
	Header = "Grail-Dev-Error"
	// RoutesPath is the address of the development server's list of routes.
	RoutesPath = "/_grail/routes"
)

// Truncated ends a message or stack that was too long to send.
const Truncated = "\n[truncated]"

const (
	limit      = 8 << 10
	causeLimit = 1 << 10
)

// Detail describes one failure. Stack is set for a panic, and for an error that
// the app reported itself. ReturnedBy names the function that returned an
// error to Grail, written as in Route. Method and Routes are set
// when no route took the request. Help is set when Grail refused a form,
// and says how to fix it. Method is then empty unless the address is wrong too.
type Detail struct {
	Title      string `json:"title"`
	Message    string `json:"message"`
	Stack      string `json:"stack,omitempty"`
	ReturnedBy string `json:"returned_by,omitempty"`
	Route      string `json:"route,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
	Method     string `json:"method,omitempty"`
	Help       string `json:"help,omitempty"`
	Allow      string `json:"allow,omitempty"` // Methods that a refused form's address accepts.

	Causes     []Cause `json:"causes,omitempty"`
	MoreCauses bool    `json:"more_causes,omitzero"`

	Routes     []Route `json:"routes,omitempty"`
	MoreRoutes bool    `json:"more_routes,omitzero"`
	NoRoutes   bool    `json:"no_routes,omitzero"` // The app could not read its list.
}

// Route is one registered pattern. Handler is a function or type written as
// Go names it in a stack trace, or empty if only Grail's wrapper is known.
// A # before the method marks an action whose own function isn't known.
// Site is the file and line that registered it.
type Route struct {
	Pattern string `json:"pattern"`
	Handler string `json:"handler,omitempty"`
	Site    string `json:"site,omitempty"`
}

// Cause is one error in a chain, from the outside in. Message leaves out the
// text of the errors inside it. Name is a known variable that errors.Is finds.
// Joined counts the errors directly inside it if there are several. Branch
// numbers the first entry of each. Depth counts the joins around an entry.
type Cause struct {
	Message string `json:"message,omitempty"`
	Type    string `json:"type"`
	Package string `json:"package,omitempty"`
	Name    string `json:"name,omitempty"`
	// NamePackage is the import path of Name. Package is that of Type.
	NamePackage string `json:"name_package,omitempty"`

	Joined int `json:"joined,omitzero"`
	Branch int `json:"branch,omitzero"`
	Depth  int `json:"depth,omitzero"`

	// At is where this text starts in the detail's message, or -1.
	At int `json:"at"`
	// Cut means that the list leaves out something inside this error.
	Cut bool `json:"cut,omitzero"`
}

// Exported reports whether other packages can use a type such as *pkg.Name.
func Exported(kind string) bool {
	_, name, ok := strings.Cut(kind, ".")
	first, _ := utf8.DecodeRuneInString(name)
	return ok && unicode.IsUpper(first)
}

type key struct{}

type state struct {
	started  atomic.Bool
	returned atomic.Pointer[returned]
	wanted   bool
}

type returned struct {
	err error
	by  string
}

// SetReturned remembers which function an error came from. A nil error forgets
// the last one.
func SetReturned(ctx context.Context, err error, by string) {
	if s := from(ctx); s != nil {
		s.returned.Store(&returned{err, by})
	}
}

// Returned is the last error given to SetReturned, and its function.
func Returned(ctx context.Context) (by string, err error) {
	if s := from(ctx); s != nil {
		if last := s.returned.Load(); last != nil {
			return last.by, last.err
		}
	}
	return "", nil
}

// Handler recognizes the development server's requests. The token never
// reaches application code. An inner handler keeps the outer one's decision.
func Handler(next http.Handler, token string) http.Handler {
	if token == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if Active(r.Context()) {
			next.ServeHTTP(w, r)
			return
		}
		s := &state{wanted: subtle.ConstantTimeCompare([]byte(r.Header.Get(Token)), []byte(token)) == 1}
		r = r.WithContext(context.WithValue(r.Context(), key{}, s))
		r.Header = r.Header.Clone()
		r.Header.Del(Token)
		if s.wanted {
			w = &writer{w, s}
		}
		next.ServeHTTP(w, r)
	})
}

// writer records whether a response has started. The development server uses
// HTTP/1, whose writer always supports the optional methods below.
type writer struct {
	http.ResponseWriter
	state *state
}

func (w *writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *writer) WriteHeader(status int) {
	if status >= 200 || status == http.StatusSwitchingProtocols {
		w.state.started.Store(true)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *writer) Write(b []byte) (int, error) {
	w.state.started.Store(true)
	return w.ResponseWriter.Write(b)
}

func (w *writer) Flush() { _ = w.FlushError() }

func (w *writer) FlushError() error {
	w.state.started.Store(true)
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *writer) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.state.started.Store(true)
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func from(ctx context.Context) *state {
	s, _ := ctx.Value(key{}).(*state)
	return s
}

// Active reports whether a development server is in front of the app.
func Active(ctx context.Context) bool { return from(ctx) != nil }

// Wanted reports whether this request may receive a cause and its response
// can still carry one.
func Wanted(ctx context.Context) bool {
	s := from(ctx)
	return s != nil && s.wanted && !s.started.Load()
}

// Attach adds the cause to a response that has not started.
func Attach(ctx context.Context, w http.ResponseWriter, d Detail) {
	if !Wanted(ctx) {
		return
	}
	d.Message, d.Stack = clip(d.Message, limit), clip(d.Stack, limit)
	for i := range d.Causes {
		d.Causes[i].Message = clip(d.Causes[i].Message, causeLimit)
	}
	if data, err := json.Marshal(d); err == nil {
		w.Header().Set(Header, base64.RawURLEncoding.EncodeToString(data))
	}
}

func clip(s string, limit int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= limit {
		return s
	}
	end := limit
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + Truncated
}

// Take removes the cause from a response. It reports false if the header is
// missing or malformed.
func Take(h http.Header) (Detail, bool) {
	raw := h.Get(Header)
	h.Del(Header)
	var d Detail
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if raw == "" || err != nil || json.Unmarshal(data, &d) != nil {
		return Detail{}, false
	}
	return d, true
}
