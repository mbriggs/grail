package webtest

import (
	"cmp"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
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

// AssertRoutes checks that every link and form on a page goes to a route of the application,
// so that a changed address or a missing action fails the test of the page that leads there. It
// opens nothing. It shows that there's a route and not that its record exists, and a folder of
// files answers for any name in it. A link to another site, a mail address or a place on the same
// page isn't checked. One that runs a script fails, as the browser's security rules refuse it too.
// See AssertFormRoutes for what else holds for both.
func (s *Session) AssertRoutes(page *httptest.ResponseRecorder) {
	s.t.Helper()
	s.AssertFormRoutes(page)
	app, _ := s.handler.(interface{ Answers(*http.Request) bool })
	at := s.address(page)
	var missing []string
	for n := range document(s.t, page).Descendants() {
		if n.DataAtom != atom.A && n.DataAtom != atom.Area || !hasAttribute(n, "href") || inTemplate(n) {
			continue
		}
		to := strings.TrimSpace(attribute(n, "href"))
		if strings.HasPrefix(to, "#") {
			continue // The browser stays on the page, even one that only a POST shows.
		}
		target, err := at.Parse(to)
		if err == nil && !runs(target) && !s.ours(target) {
			continue
		}
		if err == nil && !runs(target) {
			target.Path = cmp.Or(target.Path, "/")
			method, r := turboMethod(n), &http.Request{Method: http.MethodGet, URL: target, Host: s.origin.Host}
			if method != http.MethodGet { // Turbo sends a form with the method in a field.
				r.Method, r.PostForm = http.MethodPost, url.Values{"_method": {method}}
			}
			if app.Answers(r) {
				continue
			}
			to = method + " " + target.EscapedPath()
		}
		missing = append(missing, to)
	}
	s.reportMissing("link", at, missing)
}

// runs reports an address that holds a script or a page of its own instead of leading anywhere.
func runs(u *url.URL) bool {
	return u.Scheme == "javascript" || u.Scheme == "vbscript" || u.Scheme == "data"
}

// ours reports whether an address is on this site, however it's written.
func (s *Session) ours(u *url.URL) bool {
	host := func(u *url.URL) string {
		port := map[string]string{"http": ":80", "https": ":443"}[u.Scheme]
		return strings.TrimSuffix(strings.ToLower(u.Host), port)
	}
	return u.Scheme == s.origin.Scheme && host(u) == host(s.origin)
}

// turboMethod is the method that a link asks Turbo for, unless Turbo is off there.
func turboMethod(link *html.Node) string {
	for n := link; n != nil; n = n.Parent {
		if hasAttribute(n, "data-turbo") {
			if attribute(n, "data-turbo") == "false" {
				return http.MethodGet
			}
			break
		}
	}
	return strings.ToUpper(cmp.Or(attribute(link, "data-turbo-method"), http.MethodGet))
}

// reportMissing runs outside the loops over a page, whose iterators would hide the line of the test.
func (s *Session) reportMissing(kind string, page *url.URL, missing []string) {
	s.t.Helper()
	for i, to := range missing {
		if !slices.Contains(missing[:i], to) {
			s.t.Errorf("a %s on %s goes to %s, which isn't a route", kind, page.RequestURI(), to)
		}
	}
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
	var missing []string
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
			if runs(form.target) {
				missing = append(missing, form.target.String())
				continue
			}
			if !s.ours(form.target) {
				continue
			}
			target := *form.target
			target.Path = cmp.Or(target.Path, "/")
			r := &http.Request{Method: http.MethodGet, URL: &target, Host: s.origin.Host}
			if form.post {
				values, _ := form.values(s.t, nil)
				r.Method, r.PostForm = http.MethodPost, values
			}
			if !app.Answers(r) {
				missing = append(missing, form.method+" "+target.EscapedPath())
			}
		}
	}
	s.reportMissing("form", at, missing)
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
