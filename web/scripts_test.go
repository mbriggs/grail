package web_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mbriggs/grail/web"
)

func TestScriptPolicy(t *testing.T) {
	dirs := []string{"/chat/assets/", "https://cdn.example:8443/assets/assets/"}
	p := web.ScriptPolicy{Scripts: dirs, Worker: "/chat/service-worker.js"}
	handler := p.Handler(http.NotFoundHandler())
	dirs[0] = "/"
	const base = "frame-ancestors 'none'; object-src 'none'; base-uri 'self'; script-src "
	const blocked = base + "'none'; worker-src 'none'"
	for _, host := range []string{"app.example", "app.example:8443", "localhost:3000", "127.0.0.1:8080", "app.example"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		want := base + host + "/chat/assets/ https://cdn.example:8443/assets/assets/; worker-src " + host + "/chat/service-worker.js"
		if got := w.Header().Get("Content-Security-Policy"); got != want {
			t.Fatalf("host %q: %q", host, got)
		}
	}
	for _, host := range []string{"", "*", "a:*", "a;b", "a b", "a,b", "a/b", "a:1\r\nX: a", "a@b", "https:", "[::1]"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if got := w.Header().Get("Content-Security-Policy"); got != blocked {
			t.Fatalf("host %q: %q", host, got)
		}
	}
	for _, dir := range []string{"", "/", "//", "/../", "/a//", "/a/./", "/a/%2e/", "assets/", "/assets", "https://*/js/", "https://cdn.example/", "https://user@cdn.example/js/", "/js/; default-src */"} {
		t.Run(dir, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted invalid directory")
				}
			}()
			web.ScriptPolicy{Scripts: []string{dir}}.Handler(http.NotFoundHandler())
		})
	}
}

func TestInvalidWorkerPath(t *testing.T) {
	for _, path := range []string{"/", "/workers/", "/../sw.js", "https://cdn.example/sw.js", "/sw.js; script-src *"} {
		t.Run(path, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted invalid worker path")
				}
			}()
			web.ScriptPolicy{Worker: path}.Handler(http.NotFoundHandler())
		})
	}
}
