package web_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/web"
)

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
	config := web.App{Hosts: []string{"shop.example", "[::1]:4000"}, TrustedProxies: "192.0.2.0/24", Scripts: &web.ScriptPolicy{}}
	h, err := config.Handler(next)
	if err != nil {
		t.Fatal(err)
	}
	config.Hosts[0] = "changed.example"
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
	for _, host := range []string{"", "*", "https://shop.example", "shop.example:65536", "a@shop.example", "[invalid]"} {
		if _, err := (web.App{Hosts: []string{host}}).Handler(next); err == nil {
			t.Fatal(host)
		}
	}
	if _, err := (web.App{TrustedProxies: "bad"}).Handler(next); err == nil {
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
	app := web.App{Hosts: []string{"shop.example"}, TrustedProxies: "192.0.2.0/24"}
	h, err := app.Routes(web.NewRoutes(api), web.NewRoutes(http.NewServeMux()))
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
