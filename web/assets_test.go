package web_test

import (
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

func TestAssetVersion(t *testing.T) {
	source := fstest.MapFS{
		"entry.js": {Data: []byte("import './dep.js'")},
		"dep.js":   {Data: []byte("start()")},
	}
	version := func() string {
		t.Helper()
		assets, err := web.LoadAssets(source, ".")
		if err != nil {
			t.Fatal(err)
		}
		return assets.Version()
	}
	initial := version()
	source[".private"] = &fstest.MapFile{}
	source[".git/config"] = &fstest.MapFile{}
	if initial == "" || version() != initial {
		t.Fatal("unchanged public files must produce a stable version")
	}
	source["dep.js"].Data = []byte("other()")
	changed := version()
	if changed == initial {
		t.Fatal("missed a same-length change to an imported module")
	}
	source["renamed.js"] = source["dep.js"]
	delete(source, "dep.js")
	if version() == changed {
		t.Fatal("missed a renamed module")
	}
}

// digestStart is the part of a file's digest that its URL has.
func digestStart(body string) []byte {
	sum := sha256.Sum256([]byte(body))
	return sum[:12]
}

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
			if _, pathErr := a.Path(bad); pathErr == nil {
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
	version := fmt.Sprintf("a b#1-%x.css", digestStart("a{}"))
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
		test.handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", test.target, nil))
		if w.Code != 200 || w.Body.String() != test.body || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
			t.Fatalf("%s: %d %q %v", test.target, w.Code, w.Body, w.Header())
		}
	}
	// A browser may reach a different instance on each revalidation.
	logical := "/assets/" + url.PathEscape(name)
	var tag string
	for _, tc := range []struct {
		server http.Handler
		body   string
		status int
	}{{server: old, status: 200, body: "a{}"}, {server: old, status: 304, body: ""}, {server: next, status: 200, body: "b{}"}, {server: next, status: 304, body: ""}} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", logical, nil)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		tc.server.ServeHTTP(w, req)
		got := w.Header().Get("ETag")
		if w.Code != tc.status || w.Body.String() != tc.body || got == "" || (got == tag) != (tc.status == 304) {
			t.Fatalf("revalidating %q: %d %q %q", tag, w.Code, got, w.Body)
		}
		tag = got
	}
	for _, target := range []string{first, "/assets/.env"} {
		w := httptest.NewRecorder()
		next.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", target, nil))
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

func TestNestedAsset(t *testing.T) {
	t.Parallel()
	a, err := web.LoadAssets(fstest.MapFS{
		"public/controllers/a b.js":     {Data: []byte("run()")},
		"public/controllers/.env":       {Data: []byte("private")},
		"public/.git/config":            {Data: []byte("private")},
		"public/controllers/.x/file.js": {Data: []byte("private")},
		"secret.js":                     {Data: []byte("private")},
	}, "public")
	if err != nil {
		t.Fatal(err)
	}
	version, err := a.Path("controllers/a b.js")
	if err != nil || !strings.HasPrefix(version, "/assets/controllers/a%20b-") {
		t.Fatal(version, err)
	}
	nested, flat := http.NewServeMux(), http.NewServeMux()
	nested.Handle("GET /assets/{name...}", a)
	flat.Handle("GET /assets/{name}", a)
	status := func(mux http.Handler, target string) int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", target, nil))
		return w.Code
	}
	for _, target := range []string{version, "/assets/controllers/a%20b.js"} {
		if status(nested, target) != 200 || status(flat, target) != 404 {
			t.Fatal(target)
		}
	}
	for _, target := range []string{"/assets/controllers/.env", "/assets/.git/config", "/assets/controllers/.x/file.js", "/assets/secret.js", "/assets/controllers", "/assets/controllers/"} {
		if status(nested, target) != 404 {
			t.Fatal("served", target)
		}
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
		body              string
		status            int
	}{
		{method: "GET", validator: "", status: 200, body: "run()"},
		{method: "HEAD", validator: "", status: 200, body: ""},
		{method: "GET", validator: "current", status: 304, body: ""},
		{method: "GET", validator: `"old"`, status: 200, body: "run()"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, "/assets/app.js", nil)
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
		a.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", target, nil))
		if got := w.Header().Get("Cache-Control"); got != "private, no-cache" {
			t.Fatal(target, got)
		}
	}
}

func TestAssetEncoding(t *testing.T) {
	const name = "光.css"
	body := strings.Repeat("body { color: blue }\n", 130)
	a, err := web.LoadAssets(fstest.MapFS{name: {Data: []byte(body)}, "raw.mp3": {Data: []byte(body)}}, ".")
	if err != nil {
		t.Fatal(err)
	}
	version, err := a.Path(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/assets/" + name, version} {
		request := func(method, accept, match, none, ranges string, status int) *httptest.ResponseRecorder {
			t.Helper()
			r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
			r.Header["Accept-Encoding"] = strings.Split(accept, "|")
			r.Header.Set("If-Match", match)
			r.Header.Set("If-None-Match", none)
			r.Header.Set("Range", ranges)
			w := httptest.NewRecorder()
			w.Header().Set("Vary", "Origin")
			a.ServeHTTP(w, r)
			if w.Code != status || strings.Join(w.Header().Values("Vary"), ",") != "Origin,Accept-Encoding" {
				t.Fatalf("%s %s: %d %v", path, accept, w.Code, w.Header())
			}
			return w
		}
		raw := request("GET", "", "", "", "", 200)
		zipped := request("GET", "br, GZIP", "", "", "", 200)
		tag := zipped.Header().Get("ETag")
		if tag == "" || tag == raw.Header().Get("ETag") || raw.Body.String() != body || zipped.Header().Get("Content-Encoding") != "gzip" || zipped.Header().Get("Content-Type") != raw.Header().Get("Content-Type") {
			t.Fatal(raw.Header(), zipped.Header())
		}
		z, err := gzip.NewReader(strings.NewReader(zipped.Body.String()))
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(z)
		if err != nil || string(decoded) != body {
			t.Fatalf("decoded=%d: %v", len(decoded), err)
		}
		testcases.Close(t, z)
		for _, value := range []string{"*", "br|gzip;q=0.4", "identity;q=0, gzip", "gzip;q=1.000"} {
			got := request("GET", value, "", raw.Header().Get("ETag"), "", 200)
			if got.Body.String() != zipped.Body.String() {
				t.Fatal(value)
			}
		}
		for _, value := range []string{"br", "gzip;q=0|*", "gzip;q=0.5, identity", "gzip;q=1.1"} {
			got := request("GET", value, "", tag, "", 200)
			if got.Body.String() != body || got.Header().Get("Content-Encoding") != "" {
				t.Fatal(value)
			}
		}
		request("GET", "*;q=0", "", "", "", 406)
		request("GET", "gzip;q=0,identity;q=0", "", "", "", 406)
		for _, w := range []*httptest.ResponseRecorder{
			request("GET", "gzip", "", tag, "", 304),
			request("GET", "gzip", raw.Header().Get("ETag"), "", "", 412),
		} {
			if w.Body.Len() != 0 || w.Header().Get("Content-Length") != "" || w.Header().Get("Content-Encoding") != "" {
				t.Fatal(w)
			}
		}
		head := request("HEAD", "gzip", "", "", "", 200)
		if head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(zipped.Body.Len()) || head.Header().Get("ETag") != tag {
			t.Fatal(head)
		}
		if request("GET", "gzip", "", "", "bytes=0-2,5-6", 200).Body.String() != zipped.Body.String() {
			t.Fatal("partial gzip")
		}
		if request("GET", "identity", "", "", "bytes=0-2", 206).Body.String() != body[:3] {
			t.Fatal("identity range")
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/assets/raw.mp3", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	a.ServeHTTP(w, r)
	if w.Body.String() != body || w.Header().Get("Content-Encoding") != "" {
		t.Fatal("encoded audio")
	}
}

// A tab from before the upgrade asks for the long name. Bundlers use shorter ones.
func TestAssetFingerprintLength(t *testing.T) {
	t.Parallel()
	const body = "start()"
	bundled := "chunk-0123456789abcdef0123.js"
	assets, err := web.LoadAssets(fstest.MapFS{"entry.js": {Data: []byte(body)}, bundled: {Data: []byte(body)}}, ".")
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	short, err := assets.Path("entry.js")
	if err != nil || short != "/assets/entry-"+digest[:24]+".js" {
		t.Fatal(short, err)
	}
	if long, err := assets.Path("entry-" + digest + ".js"); err == nil {
		t.Error("gave the address of an old name", long)
	}
	for path, cached := range map[string]bool{short: true, "/assets/entry-" + digest + ".js": true, "/assets/" + bundled: false} {
		w := httptest.NewRecorder()
		assets.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if w.Code != http.StatusOK || w.Body.String() != body || strings.Contains(w.Header().Get("Cache-Control"), "immutable") != cached {
			t.Error(path, w.Code, w.Header())
		}
	}
	for _, name := range []string{"entry-" + digest[:24] + ".js", "entry-" + digest + ".js"} {
		if _, err := web.LoadAssets(fstest.MapFS{name: {Data: []byte(body)}}, "."); err == nil {
			t.Error("accepted a reserved name", name)
		}
	}
}
