package web_test

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/web"
)

func TestAssetSnapshot(t *testing.T) {
	const name = "a b#1.css"
	source := fstest.MapFS{name: {Data: []byte("a{}")}, ".env": {Data: []byte("private")}}
	load := func() (*http.ServeMux, string) {
		t.Helper()
		a, err := web.LoadAssets(source, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{".env", "unknown", "../secret"} {
			if _, err := a.Path(bad); err == nil {
				t.Fatalf("resolved %q", bad)
			}
		}
		mux := http.NewServeMux()
		mux.Handle("GET /assets/{name}", a)
		u, err := a.Path(name)
		if err != nil {
			t.Fatal(err)
		}
		return mux, u
	}
	old, first := load()
	version := fmt.Sprintf("a b#1-%x.css", sha256.Sum256([]byte("a{}")))
	if first != "/assets/"+url.PathEscape(version) {
		t.Fatal(first)
	}
	source[name].Data[0] = 'b'
	next, second := load()
	clear(source)
	for _, test := range []struct {
		handler      http.Handler
		target, body string
	}{{old, first, "a{}"}, {next, second, "b{}"}} {
		w := httptest.NewRecorder()
		test.handler.ServeHTTP(w, httptest.NewRequest("GET", test.target, nil))
		if w.Code != 200 || w.Body.String() != test.body || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
			t.Fatalf("%s: %d %q %v", test.target, w.Code, w.Body, w.Header())
		}
	}
	for _, target := range []string{first, "/assets/.env"} {
		w := httptest.NewRecorder()
		next.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		if w.Code != 404 {
			t.Fatalf("%s: %d", target, w.Code)
		}
	}
	// A future build must not publish another file under an old immutable URL.
	source[version] = &fstest.MapFile{Data: []byte("new")}
	if _, err := web.LoadAssets(source, "."); err == nil {
		t.Fatal("accepted an old fingerprint as a logical name")
	}
}
