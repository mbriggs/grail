package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestAssetDeployment(t *testing.T) {
	serve := func(body string) http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /assets/{name}", assets(fstest.MapFS{
			"assets/app.css":         {Data: []byte(body)},
			"assets/sub/file.css":    {Data: []byte("nested")},
			"templates/private.html": {Data: []byte("private")},
		}))
		return mux
	}
	fetch := func(h http.Handler, path, tag string, status int, body string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || w.Body.String() != body {
			t.Fatalf("%s got %d %q", path, w.Code, w.Body.String())
		}
		if status == 200 && (!strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") || !strings.Contains(w.Header().Get("Cache-Control"), "no-cache")) {
			t.Fatal(w.Header())
		}
		return w.Header().Get("ETag")
	}
	const url = "/assets/app.css"
	first, next := serve("a{}"), serve("b{}")
	old := fetch(first, url, "", 200, "a{}")
	if old == "" || fetch(first, url, old, 304, "") != old {
		t.Fatal("missing stable validator")
	}
	fresh := fetch(next, url, old, 200, "b{}")
	if fresh == "" || fresh == old || fetch(next, url, fresh, 304, "") != fresh {
		t.Fatal("stale validator")
	}
	for _, name := range []string{"%2e", "%2e%2e%2ftemplates%2fprivate.html", "sub%2ffile.css", "absent.css"} {
		fetch(next, "/assets/"+name, old, 404, "404 page not found\n")
	}
}
