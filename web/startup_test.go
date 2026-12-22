package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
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
	for k, v := range map[string]string{"GRAIL_ENV": "", "GRAIL_DEBUG_ERRORS": "1", "GRAIL_RELOAD_VIEWS": "1", "GRAIL_DEV_ERRORS": "token", "GRAIL_ALLOWED_HOSTS": "*", "GRAIL_TRUSTED_PROXIES": "0.0.0.0/0"} {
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
