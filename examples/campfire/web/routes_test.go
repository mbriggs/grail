package web_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestHealth(t *testing.T) {
	t.Setenv("GRAIL_TRUSTED_PROXIES", "192.0.2.0/24")
	handler, err := web.Routes(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "http://shop.example")
	for path, want := range map[string]int{"/up": http.StatusOK, "/up.json": http.StatusOK, "/": http.StatusBadRequest} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		req.RemoteAddr = "192.0.2.10:443"
		client.Do(req, want)
	}
}

func TestRequestIDs(t *testing.T) {
	t.Parallel()
	app, err := web.Routes(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "http://campfire.example")
	seen := map[string]bool{"": true, "caller": true}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"POST", "/session", 403},
		{"GET", "/session", 405},
		{"GET", "/rooms/1", 302},
		{"POST", "/rooms/1/bot/messages", 303},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
		r.Header.Set("X-Request-ID", "caller")
		id := client.Do(r, tc.status).Header().Get("X-Request-ID")
		if seen[id] {
			t.Errorf("%s returned missing or reused ID %q", tc.path, id)
		}
		seen[id] = true
	}
	if id := client.Get("/service-worker.js", 200).Header().Get("X-Request-ID"); seen[id] {
		t.Error("missing or reused public request ID")
	}
}
