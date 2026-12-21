package web_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/web"
)

func testEnv(hosts, proxies string) func(string) string {
	return func(key string) string {
		switch key {
		case "GRAIL_ALLOWED_HOSTS":
			return hosts
		case "GRAIL_TRUSTED_PROXIES":
			return proxies
		}
		return ""
	}
}

func TestApp(t *testing.T) {
	if _, err := (web.App{}).Handler(nil); err == nil {
		t.Fatal("accepted a missing handler")
	}
	if _, err := (web.App{DisableCSP: true, Scripts: &web.ScriptPolicy{}}).Handler(http.NotFoundHandler()); err == nil {
		t.Fatal("accepted a script policy with CSP disabled")
	}
	for _, limits := range []web.FormProtection{{MaxBytes: -1}, {MaxMultipartBytes: -1}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("accepted negative form limit")
				}
			}()
			limits.Handler(http.NotFoundHandler())
		}()
	}
	route, routeErr := (web.App{}).Handler((web.ScriptPolicy{}).Handler(http.NotFoundHandler()))
	if routeErr != nil {
		t.Fatal(routeErr)
	}
	rec := httptest.NewRecorder()
	route.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal(rec.Header())
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !web.IsHTTPS(r) || web.RequestID(r.Context()) != w.Header().Get("X-Request-ID") {
			t.Error("missing request metadata")
		}
		w.WriteHeader(204)
	})
	config := web.App{Env: testEnv("shop.example, [::1]:4000", "192.0.2.0/24"), Scripts: &web.ScriptPolicy{}}
	h, err := config.Handler(next)
	if err != nil {
		t.Fatal(err)
	}
	config.Env = testEnv("changed.example", "")
	for _, tc := range []struct {
		host, method string
		status       int
	}{
		{"SHOP.example", "GET", 204},
		{"[::1]:4000", "GET", 204},
		{"shop.example", "POST", 403},
		{"changed.example", "GET", 403},
		{"shop.example:4000", "GET", 204},
		{"[::1]:4001", "GET", 403},
		{"shop.example:bad", "GET", 403},
		{"shop.example.evil", "GET", 403},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, "/", nil)
		r.Host = tc.host
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", "203.0.113.1")
		r.Header.Set("X-Forwarded-Host", "shop.example")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("X-Request-ID") == "" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatal(tc, w.Code, w.Header())
		}
		if tc.status == 204 && !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatal("missing policy")
		}
		if tc.status == 403 && tc.method == "GET" && w.Header().Get("Set-Cookie") != "" {
			t.Fatal("processed rejected host")
		}
	}
	if _, err := (web.App{Scripts: &web.ScriptPolicy{Worker: "bad"}}).Handler(next); err == nil {
		t.Fatal("accepted bad worker")
	}
	for _, host := range []string{"shop.example,", "*", "https://shop.example", "shop.example:65536", "a@shop.example", "[invalid]"} {
		if _, err := (web.App{Env: testEnv(host, "")}).Handler(next); err == nil {
			t.Fatal(host)
		}
	}
	if _, err := (web.App{Env: testEnv("", "bad")}).Handler(next); err == nil {
		t.Fatal("accepted invalid proxy")
	}
}

func TestAPIDeploymentPolicy(t *testing.T) {
	api := http.NewServeMux()
	api.HandleFunc("POST /notify", func(w http.ResponseWriter, r *http.Request) {
		if !web.IsHTTPS(r) || web.RequestID(r.Context()) == "" {
			t.Error("missing proxy or request metadata")
		}
		if web.Token(r) != "" {
			t.Error("browser token issued to API")
		}
		w.WriteHeader(http.StatusAccepted)
	})
	app := web.App{Env: testEnv("shop.example", "192.0.2.0/24"), API: api}
	h, err := app.Handler(http.NewServeMux())
	if err != nil {
		t.Fatal(err)
	}
	for host, status := range map[string]int{"unknown.example": 403, "shop.example": 202} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/notify", nil)
		req.Host = host
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-For", "203.0.113.1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("Set-Cookie") != "" || w.Header().Get("X-Request-ID") == "" {
			t.Fatal(host, w.Code, w.Header())
		}
	}
}

func TestPublicDeploymentPolicy(t *testing.T) {
	env := map[string]string{
		"GRAIL_ENV":             "production",
		"GRAIL_ALLOWED_HOSTS":   "shop.example",
		"GRAIL_TRUSTED_PROXIES": "10.0.0.0/8",
	}
	public := http.NewServeMux()
	public.HandleFunc("POST /files/{name}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") != "sample" || web.Token(r) != "" || web.RequestID(r.Context()) == "" {
			t.Fatal("public endpoint lost wildcard or request ID, or reached form processing")
		}
		w.WriteHeader(http.StatusAccepted)
	})
	config := web.App{Env: func(name string) string { return env[name] }, Health: true, Public: public}
	browser := http.NewServeMux()
	browser.HandleFunc("POST /files/{name}", func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("browser route shadowed public endpoint")
	})
	handler, err := config.Handler(browser)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, url string
		status      int
	}{
		{"POST", "https://shop.example/files/sample", 202},
		{"POST", "http://shop.example/files/sample", 403},
		{"POST", "https://other.example/files/sample", 403},
		{"GET", "http://localhost/up", 200},
		{"GET", "http://localhost/up.json", 200},
		{"POST", "http://localhost/up", 403},
		{"GET", "http://localhost/ignored/../up", 403},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.url, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("X-Request-ID") == "" || w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s %s: %d %v", tc.method, tc.url, w.Code, w.Header())
		}
	}
	env["GRAIL_DEBUG_ERRORS"] = "1"
	if _, err := config.Handler(nil); err == nil {
		t.Error("enabled debug errors in production")
	}
	if _, err := (web.App{API: public}).Handler(http.NotFoundHandler()); err == nil {
		t.Error("accepted API alongside opaque browser handler")
	}
}
