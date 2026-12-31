package webtest

import (
	"cmp"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mbriggs/grail/internal/deverror"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Routes lists the patterns that an application's handler answers, such as
// "GET /orders/{id}", sorted, with those of App.Public and App.API. One without a method,
// such as "/mcp", answers every method. Compare them with a
// table in your test, so that nobody adds a route without deciding who may use it.
//
// The handler has to be the one from App.Handler, since a handler of your own around it
// would hide the routes. App.Wrap runs one around the browser routes. Routes doesn't list
// what such a handler answers by itself.
func Routes(t testing.TB, handler http.Handler) []string {
	t.Helper()
	app, ok := handler.(interface {
		RegisteredRoutes() ([]deverror.Route, bool)
	})
	if !ok {
		t.Fatalf("webtest: can't list the routes of a %T. Pass the handler from web.App.Handler, and wrap it with App.Wrap", handler)
	}
	routes, ok := app.RegisteredRoutes()
	if !ok {
		t.Fatalf("webtest: can't list the routes. Pass web.App.Handler a mux or Routes.Handler, and wrap it with App.Wrap")
	}
	patterns := make([]string, len(routes))
	for i, route := range routes {
		patterns[i] = route.Pattern
	}
	return patterns
}

// AssertFormRoutes checks that every form on a page goes to a route of the application, by
// its method and address. A button's own address counts too. It sends nothing, so it doesn't
// show that the visitor may use the route or that the form has the right fields. A form for
// another site isn't checked. An address that only a handler in App.Wrap answers has no route.
// The session needs the handler that Routes takes, and has to have opened the page itself.
func (s *Session) AssertFormRoutes(page *httptest.ResponseRecorder) {
	s.t.Helper()
	Routes(s.t, s.handler) // It explains what is wrong with a handler that hides them.
	app, ok := s.handler.(interface{ Answers(*http.Request) bool })
	if _, opened := s.pages.Load(page); !ok || !opened {
		s.t.Fatal("webtest: check the forms of a page that this session opened")
	}
	doc, at := document(s.t, page), s.address(page)
	reported := map[string]bool{}
	for n := range doc.Descendants() {
		if n.DataAtom != atom.Form || inTemplate(n) {
			continue
		}
		for _, form := range submissions(s.t, doc, n, at) {
			// Without an address of its own, a form with buttons leaves it to them. Only a
			// script could send it to the page's address.
			if form.button == nil && !hasAttribute(n, "action") && hasButton(doc, n) {
				continue
			}
			if form.target.Scheme != s.origin.Scheme || form.target.Host != s.origin.Host {
				continue
			}
			target := *form.target
			target.Path = cmp.Or(target.Path, "/")
			r := &http.Request{Method: http.MethodGet, URL: &target, Host: target.Host}
			if form.post {
				values, _ := form.values(s.t, nil)
				r.Method, r.PostForm = http.MethodPost, values
			}
			to := form.method + " " + target.EscapedPath()
			if !reported[to] && !app.Answers(r) {
				reported[to] = true
				s.t.Errorf("a form on %s goes to %s, which isn't a route", at.RequestURI(), to)
			}
		}
	}
}

// hasButton also counts a disabled button and one that closes a dialog.
func hasButton(doc, form *html.Node) bool {
	for n := range doc.Descendants() {
		if (n.DataAtom == atom.Button || n.DataAtom == atom.Input) && isSubmit(n) && formOwner(doc, n) == form {
			return true
		}
	}
	return false
}
