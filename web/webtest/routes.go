package webtest

import (
	"net/http"
	"testing"

	"github.com/mbriggs/grail/internal/deverror"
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
