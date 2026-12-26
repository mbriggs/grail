package web_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/web"
)

func corsApp(t *testing.T) http.Handler {
	t.Helper()
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }
	public, api, browser := http.NewServeMux(), http.NewServeMux(), http.NewServeMux()
	public.HandleFunc("POST /custom/designs", ok)
	public.HandleFunc("GET /custom/designs", ok)
	public.HandleFunc("GET /custom/broken", func(w http.ResponseWriter, r *http.Request) { web.Failure(w, r, errCounter) })
	public.HandleFunc("POST /mcp", ok)
	public.HandleFunc("POST /{page}", ok)
	public.Handle("/custom/any/", http.HandlerFunc(ok))
	api.HandleFunc("PUT /custom/items/{id}", ok)
	browser.HandleFunc("PUT /custom/items/hidden", ok)
	browser.HandleFunc("GET /custom/page", ok)
	h, err := web.App{Public: public, API: api, CORS: []web.CORS{{
		Paths: []string{"/custom/"}, Origins: []string{"https://Shop.example:443", "http://localhost:3000"},
		AllowOrigin: func(origin string) bool { return strings.HasPrefix(origin, "http://127.0.0.1:") || origin == "null" },
		Headers:     []string{"Idempotency-Key"}, Expose: []string{"X-Request-Id"},
	}}}.Handler(browser)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestCORS(t *testing.T) {
	t.Parallel()
	app := corsApp(t)
	for _, tc := range []struct {
		name, method, path, origin, site string
		status                           int
		allowed                          bool
	}{
		{"listed write", "POST", "/custom/designs", "https://shop.example", "", 204, true},
		{"listed port", "POST", "/custom/designs", "http://localhost:3000", "", 204, true},
		{"development port", "POST", "/custom/designs", "http://127.0.0.1:5173", "", 204, true},
		{"API route", "PUT", "/custom/items/1", "https://shop.example", "", 204, true},
		{"failure", "GET", "/custom/broken", "https://shop.example", "", 500, true},
		{"unlisted write", "POST", "/custom/designs", "https://evil.example", "", 403, false},
		{"unlisted encoded path", "POST", "/%63ustom/designs", "https://evil.example", "", 403, false},
		{"unlisted repeated slash", "POST", "//custom/designs", "https://evil.example", "", 403, false},
		{"path that leaves", "POST", "/custom/../mcp", "https://shop.example", "", 307, false},
		{"escaped slash", "POST", "/custom%2Fdesigns", "https://shop.example", "", 204, false},
		{"escaped slash below", "PUT", "/custom/items/a%2F..%2Fb", "https://evil.example", "", 403, false},
		{"trailing colon", "POST", "/custom/designs", "https://shop.example:", "", 403, false},
		{"other port", "POST", "/custom/designs", "https://shop.example:8443", "", 403, false},
		{"other scheme", "POST", "/custom/designs", "http://shop.example", "", 403, false},
		{"null write", "POST", "/custom/designs", "null", "", 403, false},
		{"unlisted read", "GET", "/custom/designs", "https://evil.example", "", 204, false},
		{"picture", "GET", "/custom/designs", "", "cross-site", 204, false},
		{"cross-site write without an origin", "POST", "/custom/designs", "", "cross-site", 403, false},
		{"sibling site write without an origin", "POST", "/custom/designs", "", "same-site", 403, false},
		{"program", "POST", "/custom/designs", "", "", 204, false},
		{"same origin", "POST", "/custom/designs", "http://app.example", "same-origin", 204, false},
		{"another path", "POST", "/mcp", "https://evil.example", "", 204, false},
		{"browser route", "GET", "/custom/page", "https://shop.example", "", 204, false},
		{"browser route over the API", "PUT", "/custom/items/hidden", "https://shop.example", "", 403, false},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, "http://app.example"+tc.path, http.NoBody)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.site != "" {
			r.Header.Set("Sec-Fetch-Site", tc.site)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		h := w.Header()
		origin, expose := "", ""
		if tc.allowed {
			origin, expose = tc.origin, "Retry-After, X-Request-Id"
		}
		if w.Code != tc.status || h.Get("Access-Control-Allow-Origin") != origin || h.Get("Access-Control-Expose-Headers") != expose || h.Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("%s: %d %v", tc.name, w.Code, h)
		}
		if varies := strings.Contains(strings.Join(h.Values("Vary"), ","), "Origin"); varies != !slices.Contains([]string{"/mcp", "/custom/../mcp", "/custom%2Fdesigns"}, tc.path) {
			t.Errorf("%s: Vary %q", tc.name, h.Values("Vary"))
		}
	}
}

func TestCORSRepeatedOrigin(t *testing.T) {
	t.Parallel()
	for _, origins := range [][]string{{"", "https://evil.example"}, {"https://shop.example", "https://evil.example"}} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "http://app.example/custom/designs", http.NoBody)
		r.Header["Origin"] = origins
		w := httptest.NewRecorder()
		corsApp(t).ServeHTTP(w, r)
		if w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Error(origins, w.Code, w.Header())
		}
	}
}

func TestCORSPreflight(t *testing.T) {
	t.Parallel()
	app := corsApp(t)
	for _, tc := range []struct {
		name, path, origin, method string
		status                     int
	}{
		{"write", "/custom/designs", "https://shop.example", "POST", 204},
		{"API route", "/custom/items/1", "https://shop.example", "PUT", 204},
		{"same origin", "/custom/designs", "http://app.example", "POST", 204},
		{"unlisted site", "/custom/designs", "https://evil.example", "POST", 403},
		{"no such method", "/custom/designs", "https://shop.example", "DELETE", 404},
		{"no such route", "/custom/none", "https://shop.example", "POST", 404},
		{"browser route", "/custom/items/hidden", "https://shop.example", "PUT", 405},
		{"trace", "/custom/any/x", "https://shop.example", "trace", 403},
		{"two methods", "/custom/any/x", "https://shop.example", "POST, DELETE", 403},
		{"path that leaves", "/custom/../mcp", "https://shop.example", "POST", 307},
		{"another path", "/mcp", "https://shop.example", "POST", 404},
		{"not a preflight", "/custom/designs", "https://shop.example", "", 404},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "OPTIONS", "http://app.example"+tc.path, http.NoBody)
		r.Header.Set("Origin", tc.origin)
		if tc.method != "" {
			r.Header.Set("Access-Control-Request-Method", tc.method)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		h := w.Header()
		want := []string{"", "", "", ""}
		if tc.status == 204 {
			want = []string{tc.origin, tc.method, "Content-Type, Idempotency-Key", "600"}
		}
		for i, name := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Methods", "Access-Control-Allow-Headers", "Access-Control-Max-Age"} {
			if w.Code != tc.status || h.Get(name) != want[i] {
				t.Errorf("%s: %d, %s %q", tc.name, w.Code, name, h.Get(name))
			}
		}
	}
}

func TestCORSRefusesMistakes(t *testing.T) {
	t.Parallel()
	site := []string{"https://shop.example"}
	path := []string{"/custom/"}
	for name, entries := range map[string][]web.CORS{
		"no paths":     {{Origins: site}},
		"no origins":   {{Paths: path}},
		"any origin":   {{Paths: path, Origins: []string{"*"}}},
		"any host":     {{Paths: path, Origins: []string{"https://*.shop.example"}}},
		"null":         {{Paths: path, Origins: []string{"null"}}},
		"final slash":  {{Paths: path, Origins: []string{"https://shop.example/"}}},
		"no scheme":    {{Paths: path, Origins: []string{"shop.example"}}},
		"user":         {{Paths: path, Origins: []string{"https://ana@shop.example"}}},
		"relative":     {{Paths: []string{"custom/"}, Origins: site}},
		"wildcard":     {{Paths: []string{"/custom/{id}"}, Origins: site}},
		"unclean":      {{Paths: []string{"/custom//x"}, Origins: site}},
		"escaped":      {{Paths: []string{"/cust%6Fm/"}, Origins: site}},
		"header":       {{Paths: path, Origins: site, Headers: []string{"a b"}}},
		"every header": {{Paths: path, Origins: site, Expose: []string{"*"}}},
		"below":        {{Paths: path, Origins: site}, {Paths: []string{"/custom/library"}, Origins: site}},
		"above":        {{Paths: []string{"/custom/library"}, Origins: site}, {Paths: path, Origins: site}},
	} {
		if _, err := (web.App{Public: http.NewServeMux(), CORS: entries}).Handler(nil); err == nil {
			t.Error(name, "accepted")
		}
	}
	if _, err := (web.App{CORS: []web.CORS{{Paths: path, Origins: site}}}).Handler(http.NewServeMux()); err == nil {
		t.Error("accepted without Public or API routes")
	}
}
