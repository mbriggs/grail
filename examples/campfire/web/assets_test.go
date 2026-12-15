package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestAssetDeployment(t *testing.T) {
	serve := func(body string) http.Handler {
		mux := http.NewServeMux()
		mux.Handle("GET /assets/{name}", assets(fstest.MapFS{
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

// Keep a single origin and a real HTTP cache while changing the instance
// serving each resource. The rollout control exists only on this test mux.
func TestBrowserAssetDeployment(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db := testdb.Postgres(t, os.DirFS("../db/migrate"))
	current := Routes(db)
	next := Routes(db)
	changed := fstest.MapFS{}
	for name, marker := range map[string]string{
		"avatar.js":    "\ndocument.documentElement.dataset.avatarRevision='next'",
		"campfire.css": "\n:root { --style-revision: next }",
	} {
		key := "assets/" + name
		body, err := files.ReadFile(key)
		if err != nil {
			t.Fatal(err)
		}
		changed[key] = &fstest.MapFile{Data: append(body, marker...)}
	}
	serveNext := assets(changed)
	// The two low bits independently switch the script and stylesheet.
	const (
		script uint32 = 1 << iota
		style
	)
	var stage, revalidated, imageRequests atomic.Uint32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /deploy", func(w http.ResponseWriter, r *http.Request) {
		stage.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /assets/{name}", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.PathValue("name"), "lanyard-") {
			imageRequests.Add(1)
		}
		var bit uint32
		switch r.PathValue("name") {
		case "avatar.js":
			bit = script
		case "campfire.css":
			bit = style
		}
		if stage.Load()&bit == 0 {
			current.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("If-None-Match") != "" {
			revalidated.Or(bit)
		}
		serveNext.ServeHTTP(w, r)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if stage.Load() == 0 {
			current.ServeHTTP(w, r)
		} else {
			next.ServeHTTP(w, r)
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/assets.mjs", server.URL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("deployment: %v\n%s", err, out)
	}
	if got := imageRequests.Load(); got != 1 {
		t.Fatalf("immutable lanyard fetched %d times across four navigations", got)
	}
	if got := revalidated.Load(); got != script|style {
		t.Fatalf("browser revalidated %02b, want 11", got)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM users WHERE name='Ada'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func BenchmarkAssetRevalidation(b *testing.B) {
	serve := assets(files).ServeHTTP
	r := httptest.NewRequest(http.MethodGet, "/assets/campfire.css", nil)
	r.SetPathValue("name", "campfire.css")
	first := httptest.NewRecorder()
	serve(first, r)
	r.Header.Set("If-None-Match", first.Header().Get("ETag"))
	b.ReportAllocs()
	for b.Loop() {
		w := httptest.NewRecorder()
		serve(w, r)
		if w.Code != http.StatusNotModified || w.Body.Len() != 0 {
			b.Fatal(w.Code)
		}
	}
}
