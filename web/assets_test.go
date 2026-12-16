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

func TestLogicalAsset(t *testing.T) {
	a, err := web.LoadAssets(fstest.MapFS{"app.js": {Data: []byte("run()")}}, ".")
	if err != nil {
		t.Fatal(err)
	}
	var tag string
	for _, tc := range []struct {
		method, validator string
		status            int
		body              string
	}{
		{"GET", "", 200, "run()"},
		{"HEAD", "", 200, ""},
		{"GET", "current", 304, ""},
		{"GET", `"old"`, 200, "run()"},
	} {
		r := httptest.NewRequest(tc.method, "/assets/app.js", nil)
		if tc.validator == "current" {
			r.Header.Set("If-None-Match", tag)
		} else if tc.validator != "" {
			r.Header.Set("If-None-Match", tc.validator)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if tag == "" {
			tag = w.Header().Get("ETag")
		}
		if tag == "" || w.Header().Get("ETag") != tag || w.Header().Get("Cache-Control") != "public, no-cache" || w.Code != tc.status || w.Body.String() != tc.body {
			t.Errorf("%s %s: %d %v %q", tc.method, tc.validator, w.Code, w.Header(), w.Body)
		}
	}
	path, err := a.Path("app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{path, "/assets/app.js"} {
		w := httptest.NewRecorder()
		w.Header().Set("Set-Cookie", "session=private")
		a.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		if got := w.Header().Get("Cache-Control"); got != "private, no-cache" {
			t.Fatal(target, got)
		}
	}
}
