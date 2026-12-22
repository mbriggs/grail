package main

import (
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/deverror"
)

func patterns(list ...string) []deverror.Route {
	var out []deverror.Route
	for _, pattern := range list {
		out = append(out, deverror.Route{Pattern: pattern})
	}
	return out
}

func TestNearRoutes(t *testing.T) {
	t.Parallel()
	rows := routeRows(patterns(
		"DELETE /products/{id}", "GET /products", "GET /products/new", "GET /products/{id}", "GET /products/{id}/edit", "GET /{$}",
		"POST /products", "GET /files/{rest...}", "GET /rooms/{room}/@{message}", "example.com/products", "/anything", "GET /sessions",
		"GET /users/{email}/profile", "GET /sub/", "POST /hooks", "PATCH /docs/{rest...}",
	))
	for path, want := range map[string]string{
		"/product":                  "/products=/products",
		"/products/":                "/products=/products",
		"/Products":                 "/products=/products",
		"/product/5/edt":            "/products/{id}/edit=/products/5/edit",
		"/prodcuts/[FILTERED]":      "/products/{id}=",
		"/session":                  "/sessions=/sessions",
		"/room/7/@9":                "/rooms/{room}/@{message}=",
		"/nope":                     "",
		"/new":                      "/products/new=/products/new",
		"/":                         "/{$}=/",
		"/user/a@b.example/profile": "/users/{email}/profile=",
		"/product/%2e%2e/edt":       "/products/{id}/edit=",
		"/product/a%2Fb/edit":       "/products/{id}/edit=/products/a%2Fb/edit",
		"/su/":                      "/sub/=/sub/",
		"/hooks":                    "/hooks=",
		"/hook":                     "",
		"/products/5/edit/more":     "",
		"//example.com":             "",
	} {
		got := ""
		if near := nearRows(rows, path, "GET"); len(near) != 0 {
			got = near[0].Path + "=" + near[0].Link
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	odd := routeRows(patterns("GET /a#b/x?y", "GET /c%2Fd"))
	if odd[0].Link != "/a%23b/x%3Fy" || odd[1].Link != "/c%2Fd" {
		t.Errorf("a link leaves its route: %+v", odd)
	}
	near := nearRows(routeRows(patterns("GET /catalog", "GET /catalogs")), "/catalogs2", "GET")
	if len(near) != 2 || near[0].Path != "/catalogs" {
		t.Errorf("wrong order: %+v", near)
	}
	if links := routeRows(patterns("GET /a/%2e%2e/b")); links[0].Link != "" {
		t.Error("a browser would shorten the link", links[0].Link)
	}
	if distance, ok := segmentDistance([]string{strings.Repeat("a", 65)}, []string{strings.Repeat("a", 64)}); ok {
		t.Error("compared a long segment", distance)
	}
	for _, row := range rows {
		linked := slices.Contains([]string{"/{$}", "/sub/", "/products", "/products/new", "/anything", "/sessions"}, row.Path)
		if (row.Link != "") != linked {
			t.Errorf("%s: link %q", row.Path, row.Link)
		}
	}
}

func TestHiddenValues(t *testing.T) {
	t.Parallel()
	list := patterns("GET /reset/{token}", "GET example.com/invite/{secret}", "GET /files/{token...}", "GET /keys/{token}/", "GET /rooms/{room}")
	for path, want := range map[string]string{
		"/reset/sesame":      "sesame",
		"/invite/sesame":     "sesame",
		"/file/open/sesame":  "open open/sesame sesame",
		"/key/sesame/public": "sesame",
		"/rooms/5":           "",
		"/" + strings.Repeat("x", 65) + "/sesame": "sesame",
	} {
		got := slices.Sorted(maps.Keys(hiddenValues(deverror.Detail{Routes: list}, path)))
		if strings.Join(got, " ") != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	// A route beyond the end of the list may be the private one.
	if got := hiddenValues(deverror.Detail{Routes: list, MoreRoutes: true}, "/rooms/5"); !got["5"] || got["rooms"] {
		t.Error(got)
	}
}

func TestRouteHandlers(t *testing.T) {
	t.Parallel()
	s := testSource(t, "code")
	dir := filepath.Join(s.dir, "web", "products")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"a.go":       "package products\n\ntype Products struct{}\n\nfunc (c *Products) Show() {}\nfunc Hook() {}\nfunc (b *Box[T]) Show() {}\nfunc broken( {\n",
		"z_plan9.go": "package products\n\nfunc Hook() {}\n",
		"b_test.go":  "package products\n\nfunc Hidden() {}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const pkg, file = "example.com/shop/web/products.", " web/products/a.go:"
	for name, want := range map[string]string{
		pkg + "(*Products).Show":                  "Products.Show" + file + "5",
		pkg + "(*Products)#Edit":                  "Products (Edit)" + file + "3",
		pkg + "(*Products)#Show":                  "Products (Show)" + file + "5",
		pkg + "Hook":                              "Hook" + file + "6",
		pkg + "Hook.func1.2":                      "Function in Hook" + file + "6",
		pkg + "Hidden":                            "Hidden",
		pkg + "(*Box[example.com/shop/a.B]).Show": "Box.Show" + file + "7",
		"main.main.func2":                         "Function in main main.go:3",
		"main.main":                               "main main.go:3",
		"example.com/shop.main":                   "main main.go:3",
		"example.com/shop/../../x.Secret":         "...Secret",
		"github.com/a/b%2ego.(*Files).Open":       "b.go.Files.Open",
		"net/http.NotFound":                       "http.NotFound",
		"":                                        "",
	} {
		h := handlers{source: s, packages: map[string]map[string]place{}}.find(name)
		got := h.Name
		if h.File != "" {
			got += fmt.Sprintf(" %s:%d", h.File, h.Line)
		}
		if got != want && name != "example.com/shop/../../x.Secret" || (h.Link != "") != (h.File != "") {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
	listed := s.listRoutes(deverror.Detail{Routes: []deverror.Route{
		{Pattern: "GET /a", Handler: pkg + "Hook", Site: filepath.Join(s.dir, "main.go") + ":4"},
		{Pattern: "GET /b", Site: filepath.Join(s.dir, "..", "secret.go") + ":1"},
	}})
	if sites := listed.Rows[0].Sites; len(sites) != 1 || sites[0].File != "main.go" || sites[0].Line != 4 || sites[0].Link == "" || !listed.Sited {
		t.Errorf("%+v", sites)
	}
	if len(listed.Rows[1].Sites) != 0 || listed.Routes[0].String() != "GET /a  Hook  web/products/a.go:6  (set up at main.go:4)" {
		t.Errorf("%+v", listed)
	}
	rows := routeRows([]deverror.Route{{Pattern: "DELETE /a", Handler: "x"}, {Pattern: "GET /a", Handler: "y"}, {Pattern: "PATCH /a", Handler: "z"}, {Pattern: "PUT /a", Handler: "z"}})
	if got := fmt.Sprint(rows[0].Methods, len(rows[0].Actions), rows[0].Actions[1].Methods); got != "[GET PATCH PUT DELETE] 3 [PATCH PUT]" {
		t.Error(got)
	}
}

func TestRoutingPage(t *testing.T) {
	t.Parallel()
	s := testSource(t, "")
	show := func(method, path string, status int, detail deverror.Detail) (string, int, http.Header) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		r = remember(r, r)
		r.Header.Set(deverror.Token, "run")
		w := httptest.NewRecorder()
		if detail.Title != "" {
			data, err := json.Marshal(detail)
			if err != nil {
				t.Fatal(err)
			}
			w.Header().Set(deverror.Header, base64.RawURLEncoding.EncodeToString(data))
		}
		w.Header().Set("Allow", "PATCH, PUT")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "original")
		resp := w.Result()
		resp.Request = r
		if err := s.showCause(resp); err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(body), resp.StatusCode, resp.Header
	}
	miss := deverror.Detail{Title: "No route", Method: "GET", RequestID: "ID", Routes: patterns("DELETE /products/{id}", "GET /products", "PATCH /products/{id}", "POST /products")}
	page, status, header := show("GET", "http://localhost/product?a=1", 404, miss)
	for _, want := range []string{"No route matches GET /product</h1>", "Did you mean", `<a href="/products">`, "registered when it started", "PATCH /products/{id}", "&#34;kind&#34;: &#34;no_route&#34;", "## Routes"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if status != 404 || header.Get(deverror.Header) != "" || strings.Contains(page, "may have saved") || strings.Contains(page, "original") {
		t.Error("wrong response", status)
	}
	miss.Method = "POST"
	page, status, header = show("POST", "http://localhost/products/5", 405, miss)
	for _, want := range []string{"/products/5 doesn&#39;t accept POST</h1>", "This address accepts", "PATCH PUT", "<code>_method</code>", "wrong_method"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if status != 405 || header.Get("Allow") != "PATCH, PUT" || strings.Contains(page, "may have saved") {
		t.Error("changed the response", status, header)
	}
	miss.Method, miss.Routes = "GET", patterns("GET /reset/{token}/edit")
	if page, _, _ = show("GET", "http://localhost/reste/open-sesame/edit", 404, miss); strings.Contains(page, "open-sesame") || !strings.Contains(page, "/reste/[FILTERED]/edit") {
		t.Error("showed a value that a similar route calls private")
	}
	// These routes don't match segment by segment, so the header decides.
	miss.Method, miss.Routes = "POST", patterns("PATCH /files/{rest...}")
	if page, _, _ = show("POST", "http://localhost/files/a/b", 405, miss); !strings.Contains(page, "This address accepts") || !strings.Contains(page, "PATCH PUT") || !strings.Contains(page, "<code>_method</code>") {
		t.Error("lost the accepted methods", page)
	}
	miss.Method, miss.Routes, miss.NoRoutes = "GET", nil, true
	if page, _, _ = show("GET", "http://localhost/x", 404, miss); !strings.Contains(page, "can't list") || strings.Contains(page, "registered when it started") {
		t.Error("hid that the list is missing")
	}
	miss.NoRoutes = false
	if page, _, _ = show("GET", "http://localhost/x", 404, miss); !strings.Contains(page, "This app has no routes") {
		t.Error("blamed Go for an empty app")
	}
	miss.Routes, miss.MoreRoutes = patterns("GET /a"), true
	if page, _, _ = show("GET", "http://localhost/x", 404, miss); !strings.Contains(page, "The first 1 routes") || !strings.Contains(page, "routes_truncated") {
		t.Error("called a partial list complete")
	}
	page, status, _ = show("GET", "http://localhost"+deverror.RoutesPath, 404, deverror.Detail{Title: "Routes", Method: "GET", Routes: patterns("GET /a")})
	if status != 200 || !strings.Contains(page, "Routes</h1>") || !strings.Contains(page, `id="filter"`) || strings.Contains(page, "The app returned") || strings.Contains(page, "original") {
		t.Error("did not open the list", status)
	}
	// The app's own 404 stays as it is.
	for _, detail := range []deverror.Detail{{}, {Title: "Application error", Message: "x"}} {
		if page, _, _ = show("GET", "http://localhost/products/0", 404, detail); page != "original" {
			t.Error("replaced the app's own page")
		}
	}
}
