package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/deverror"
)

func patternsOf(routes []deverror.Route) []string {
	var out []string
	for _, route := range routes {
		out = append(out, route.Pattern)
	}
	return out
}

type namedController struct{ Controller }

func (*namedController) Show(context.Context) (Response, error)               { return nil, nil }
func (*namedController) Remove(context.Context, int64) (Response, error)      { return nil, nil }
func (*namedController) Swap(context.Context, int64, int64) (Response, error) { return nil, nil }
func (*namedController) Welcome(context.Context) (Response, error)            { return nil, nil }
func namedHandler(http.ResponseWriter, *http.Request)                         {}

// This cannot run in parallel because it sets the environment.
func TestHandlerNames(t *testing.T) {
	shared := func(http.HandlerFunc) http.HandlerFunc { return namedHandler2 }
	bind := func(wrap ...func(http.HandlerFunc) http.HandlerFunc) Actions {
		hidden := func(c *namedController, ctx context.Context) (Response, error) { return c.Show(ctx) }
		return BindActions(namedController{}, Methods[*namedController]{
			Show: (*namedController).Show, Edit: hidden,
			Custom: map[string]func(*namedController, context.Context) (Response, error){"Hello": (*namedController).Welcome},
			Member: map[string]func(*namedController, context.Context) (Response, error){
				"DELETE seats/{seat}": WithPathID("seat", (*namedController).Remove),
				"PATCH seats":         WithVersion((*namedController).Swap), "GET hidden": hidden,
			},
		}, wrap...)
	}
	unnamed := bind(HTMLOnly)
	t.Setenv(deverror.Env, "run")
	actions := bind(SensitiveHTML)
	mux := http.NewServeMux()
	root := NewRoutes(mux)
	rooms := root.Resources("rooms", "room", actions)
	mux.HandleFunc("GET /{$}", actions.Custom("Hello"))
	mux.HandleFunc("GET /plain/{a...}", namedHandler)
	mux.Handle("GET example.com/assets/", &Assets{})
	mux.HandleFunc("GET /unnamed", unnamed.Show)
	mux.HandleFunc("GET /shared", bind(shared).Show)
	// These share an address with a more specific pattern.
	mux.HandleFunc("GET /sub/", actions.Edit)
	mux.HandleFunc("GET /sub/{$}", actions.Show)
	mux.HandleFunc("/items", actions.Show)
	mux.HandleFunc("GET /items", actions.Edit)
	mux.Handle("GET /anonymous", struct{ http.Handler }{})
	const pkg = "github.com/mbriggs/grail/web."
	member := rooms.PrefixedMember("GET", "@{message}", actions.Show)
	routes := root.Handler(member).(orderedRoutes)
	got, ok := routes.registered(App{})
	for i, route := range got {
		if file, line, _ := strings.Cut(filepath.Base(route.Site), ":"); file != "registered_test.go" || line == "" {
			t.Errorf("%s: registered at %q", route.Pattern, route.Site)
		}
		got[i].Site = ""
	}
	want := []deverror.Route{
		{Pattern: "GET /anonymous"},
		{Pattern: "GET /items", Handler: pkg + "(*namedController)#Edit"},
		{Pattern: "GET /plain/{a...}"}, // This package's functions are hidden.
		{Pattern: "GET /rooms/{room}", Handler: pkg + "(*namedController).Show"},
		{Pattern: "GET /rooms/{room}/@{message}", Handler: pkg + "(*namedController).Show"},
		{Pattern: "GET /rooms/{room}/edit", Handler: pkg + "(*namedController)#Edit"},
		{Pattern: "DELETE /rooms/{room}/seats/{seat}", Handler: pkg + "(*namedController).Remove"},
		{Pattern: "PATCH /rooms/{room}/seats", Handler: pkg + "(*namedController).Swap"},
		{Pattern: "GET /rooms/{room}/hidden", Handler: pkg + "(*namedController)"},
		{Pattern: "GET /shared"},
		{Pattern: "GET /sub/", Handler: pkg + "(*namedController)#Edit"},
		{Pattern: "GET /sub/{$}", Handler: pkg + "(*namedController).Show"},
		{Pattern: "GET /unnamed"},
		{Pattern: "GET /{$}", Handler: pkg + "(*namedController).Welcome"},
		{Pattern: "GET example.com/assets/", Handler: pkg + "(*Assets)"},
		{Pattern: "/items", Handler: pkg + "(*namedController).Show"},
	}
	sortRoutes(want)
	if !ok || !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func namedHandler2(http.ResponseWriter, *http.Request) {}

func TestRegistered(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	handler := func(http.ResponseWriter, *http.Request) {}
	// ServeMux stores a few children in a slice and many in a map.
	want := []string{"GET /{$}", "/files/{rest...}", "/sub/", "POST example.com/hook", "GET /products/{id}", "DELETE /products/{id}", "GET /products/new"}
	for i := range 20 {
		want = append(want, fmt.Sprintf("GET /many%d/{id}/edit", i))
	}
	for _, pattern := range want {
		mux.HandleFunc(pattern, handler)
	}
	slices.Sort(want)
	if got, ok := registered(nil, mux, mux); !ok || !slices.Equal(patternsOf(got), want) {
		t.Errorf("this Go release stores patterns differently:\ngot  %q\nwant %q", got, want)
	}
}

func TestRouteMiss(t *testing.T) {
	t.Parallel()
	const token = "run"
	missing := func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
	build := func(env string, notFound string) http.Handler {
		mux, public, api := http.NewServeMux(), http.NewServeMux(), http.NewServeMux()
		root := NewRoutes(mux)
		rooms := root.Resources("rooms", "room", Actions{Index: missing, Show: missing})
		mux.HandleFunc("GET /slash/", missing)
		mux.HandleFunc("GET /up", missing)
		public.HandleFunc("GET /assets/{name}", missing)
		api.HandleFunc("POST /api/hook", missing)
		app := App{Public: public, API: api, Health: true, NotFound: notFound, Env: func(key string) string {
			if key == deverror.Env {
				return env
			}
			return ""
		}}
		handler, err := app.Handler(root.Handler(rooms.PrefixedMember("GET", "@{message}", missing)))
		if err != nil {
			t.Fatal(err)
		}
		return handler
	}
	get := func(h http.Handler, method, path, sent string) (*httptest.ResponseRecorder, deverror.Detail, bool) {
		r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		r.Header.Set("Accept", "text/html")
		r.Header.Set(deverror.Token, sent)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		detail, ok := deverror.Take(w.Header())
		return w, detail, ok
	}
	want := []string{"GET /assets/{name}", "GET /rooms", "GET /rooms/{room}", "GET /rooms/{room}/@{message}", "GET /slash/", "GET /up", "GET /up.json", "POST /api/hook"}
	for _, page := range []string{"", "<p>custom"} {
		app := build(token, page)
		for path, status := range map[string]int{"/room": 404, "/rooms/": 404, "/api/hook": 405} {
			w, detail, ok := get(app, "GET", path, token)
			if w.Code != status || !ok || detail.Title != "No route" || detail.Method != "GET" || detail.RequestID == "" || !slices.Equal(patternsOf(detail.Routes), want) {
				t.Errorf("%s: %d %+v", path, w.Code, detail)
			}
		}
		// The first two matched a route. The third is a redirect.
		for _, path := range []string{"/rooms/9", "/assets/x", "/slash"} {
			if w, detail, ok := get(app, "GET", path, token); ok {
				t.Errorf("%s: %d called a missing route %+v", path, w.Code, detail)
			}
		}
		if _, _, ok := get(app, "GET", "/room", "wrong"); ok {
			t.Error("listed routes without the token")
		}
		w, detail, _ := get(app, "GET", deverror.RoutesPath, token)
		if w.Code != 404 || detail.Title != "Routes" || !slices.Equal(patternsOf(detail.Routes), want) {
			t.Errorf("list: %d %+v", w.Code, detail)
		}
		if _, _, ok := get(app, "GET", deverror.RoutesPath, "wrong"); ok {
			t.Error("opened the list without the token")
		}
		plain := build("", page)
		for _, path := range []string{"/room", "/rooms/", "/api/hook", "/slash", "/rooms/9"} {
			a, _, _ := get(app, "GET", path, "")
			b, _, sent := get(plain, "GET", path, token)
			if sent || a.Code != b.Code || a.Body.String() != b.Body.String() || a.Header().Get("Allow") != b.Header().Get("Allow") || a.Header().Get("Location") != b.Header().Get("Location") {
				t.Errorf("%s: development changed the response: %d %d", path, a.Code, b.Code)
			}
		}
	}
	if got, ok := registered(http.NewServeMux()); !ok || len(got) != 0 {
		t.Error("an empty mux looked unreadable", got)
	}
	type loop struct{ value *loop }
	cycle := &loop{}
	cycle.value = cycle
	if got := appendPatterns(nil, reflect.ValueOf(cycle), 0); len(got) != 0 {
		t.Error(got)
	}
	mux := http.NewServeMux()
	long := strings.Repeat("x", 4000)
	for i := range 60 {
		mux.HandleFunc(fmt.Sprintf("GET /r%d/%s", i, long), missing)
	}
	big, err := App{Env: func(key string) string {
		if key == deverror.Env {
			return token
		}
		return ""
	}}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	if _, detail, _ := get(big, "GET", "/nope", token); len(detail.Routes) < 20 || len(detail.Routes) > 32 || !detail.MoreRoutes {
		t.Error("did not limit the list", len(detail.Routes), detail.MoreRoutes)
	}
}

func TestWrap(t *testing.T) {
	t.Parallel()
	mux, public := http.NewServeMux(), http.NewServeMux()
	mux.HandleFunc("GET /rooms", func(http.ResponseWriter, *http.Request) {})
	public.HandleFunc("GET /logo", func(http.ResponseWriter, *http.Request) {})
	env := func(key string) string { return map[string]string{deverror.Env: "run"}[key] }
	h, err := App{Env: env, Public: public, Wrap: func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Has("slow") {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Header.Set("Accept", "text/html")
		r.Header.Set(deverror.Token, "run")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for path, status := range map[string]int{"/rooms": 200, "/rooms?slow": 429, "/logo?slow": 200} {
		if w := get(path); w.Code != status {
			t.Errorf("%s: %d, want %d", path, w.Code, status)
		}
	}
	for _, path := range []string{deverror.RoutesPath, "/missing"} {
		if detail, ok := deverror.Take(get(path).Header()); !ok || !slices.Equal(patternsOf(detail.Routes), []string{"GET /logo", "GET /rooms"}) {
			t.Errorf("%s: %+v", path, detail.Routes)
		}
	}
	if _, err := (App{Wrap: func(http.Handler) http.Handler { return nil }}).Handler(mux); err == nil {
		t.Error("accepted a missing wrapper")
	}
}

// Use tables that lack fonts and give an old name, whatever this machine has.
func TestAssetType(t *testing.T) {
	for _, known := range []string{"", "application/font-woff"} {
		lookup := func(string) string { return known }
		for ext, want := range map[string]string{".woff2": "font/woff2", ".WOFF": "font/woff", ".ttf": "font/ttf", ".otf": "font/otf", ".webmanifest": "application/manifest+json"} {
			if got := assetType(ext, lookup); got != want {
				t.Errorf("%s with %q: %s", ext, known, got)
			}
		}
	}
	if got := assetType(".zzz", func(string) string { return "" }); got != "application/octet-stream" {
		t.Error(got)
	}
}
