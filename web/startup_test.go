package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFormStartup(t *testing.T) {
	for _, p := range []FormProtection{{MaxBytes: -1}, {MaxMultipartBytes: -1}, {MaxUploads: -1}, {StreamLimits: map[string]int64{"bad": 1}}} {
		if _, err := (App{Forms: p}).Handler(http.NotFoundHandler()); !errors.Is(err, errFormConfiguration) {
			t.Fatal(err)
		}
	}
}

func TestProduction(t *testing.T) {
	env := map[string]string{"GRAIL_ENV": "production", "GRAIL_ALLOWED_HOSTS": "shop.example, static.example", "GRAIL_TRUSTED_PROXIES": "127.0.0.1/32"}
	get := func(k string) string { return env[k] }
	for k, v := range map[string]string{"GRAIL_ENV": "", "GRAIL_DEBUG_ERRORS": "true", "GRAIL_RELOAD_VIEWS": "1", "GRAIL_DEV_ERRORS": "token", "GRAIL_ALLOWED_HOSTS": "*", "GRAIL_TRUSTED_PROXIES": "0.0.0.0/0"} {
		old := env[k]
		env[k] = v
		if _, err := Production(get); err == nil {
			t.Error(k)
		}
		env[k] = old
	}
	protect, err := Production(get)
	if err != nil {
		t.Fatal(err)
	}
	app := protect(http.NotFoundHandler())
	for _, tc := range []struct {
		host, ip, proto string
		status          int
	}{
		{"shop.example", "127.0.0.1", "https", 404}, {"static.example", "127.0.0.1", "http", 403}, {"other.example", "127.0.0.1", "https", 403}, {"shop.example", "192.0.2.1", "https", 403},
	} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "http://"+tc.host+"/", nil)
		req.RemoteAddr = tc.ip + ":1234"
		req.Header.Set("X-Forwarded-Proto", tc.proto)
		req.Header.Set("X-Forwarded-For", "192.0.2.2")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != tc.status || (w.Code == 404 && w.Header().Get("Strict-Transport-Security") == "") {
			t.Fatal(tc, w.Code)
		}
	}
}

// Each of these once started a server without its host list, HTTPS and proxy checks.
func TestCheckEnvironment(t *testing.T) {
	settings := map[string]string{"GRAIL_ALLOWED_HOSTS": "shop.example", "GRAIL_TRUSTED_PROXIES": "192.0.2.0/24"}
	for _, tc := range []struct{ env, bare, configured string }{
		{"", "set GRAIL_ENV", "set GRAIL_ENV"},
		{"prod", `unknown GRAIL_ENV "prod"`, `unknown GRAIL_ENV "prod"`},
		{"Production", "unknown", "unknown"},
		{"development", "", ""},
		{"test", "", ""},
		{"staging", "GRAIL_ALLOWED_HOSTS", ""},
		{"production", "GRAIL_ALLOWED_HOSTS", ""},
	} {
		for want, set := range map[string]map[string]string{"bare " + tc.bare: nil, "configured " + tc.configured: settings} {
			_, want, _ = strings.Cut(want, " ")
			err := CheckEnvironment(func(k string) string {
				if k == "GRAIL_ENV" {
					return tc.env
				}
				return set[k]
			})
			if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
				t.Errorf("%q with %d settings: got %v, want %q", tc.env, len(set), err, want)
			}
		}
	}
}

func TestAppEnvironment(t *testing.T) {
	for env, want := range map[string]int{"": 404, "development": 404, "staging": 403, "production": 403, "prod": 0} {
		app, err := App{Env: func(k string) string {
			return map[string]string{"GRAIL_ENV": env, "GRAIL_ALLOWED_HOSTS": "shop.example", "GRAIL_TRUSTED_PROXIES": "10.0.0.0/8"}[k]
		}}.Handler(http.NotFoundHandler())
		if want == 0 {
			if err == nil {
				t.Errorf("%q started", env)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "http://shop.example/", nil))
		if w.Code != want {
			t.Errorf("%q over plain HTTP: %d, want %d", env, w.Code, want)
		}
	}
}

// An application with its own main can still leave GRAIL_ENV unset behind a proxy.
func TestUnlistedProxyWarning(t *testing.T) {
	for _, tc := range []struct {
		trusted, header string
		want            int
	}{{"", "X-Forwarded-For", 1}, {"10.0.0.0/8", "X-Forwarded-Proto", 1}, {"192.0.2.0/24", "X-Forwarded-For", 0}, {"", "X-Other", 0}} {
		var log strings.Builder
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
		app, err := App{Env: func(k string) string { return map[string]string{"GRAIL_TRUSTED_PROXIES": tc.trusted}[k] }}.Handler(http.NotFoundHandler())
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			r.RemoteAddr = "192.0.2.1:1234"
			r.Header.Set("X-Forwarded-For", "198.51.100.7")
			r.Header.Set("X-Forwarded-Proto", "https")
			if tc.header == "X-Other" {
				r.Header = http.Header{}
			} else if tc.header == "X-Forwarded-Proto" {
				r.Header.Del("X-Forwarded-For")
			}
			app.ServeHTTP(httptest.NewRecorder(), r)
		}
		slog.SetDefault(old)
		if n := strings.Count(log.String(), "GRAIL_TRUSTED_PROXIES"); n != tc.want || strings.Contains(log.String(), "198.51.100.7") {
			t.Errorf("%+v: %d warnings in %s", tc, n, &log)
		}
	}
}
