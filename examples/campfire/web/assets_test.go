package web_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	campfire "github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBrowserRoomDeployment(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Setenv("SECRET_KEY_BASE", strings.Repeat("a", 32))
	db, admin, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	first, err := campfire.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdownSockets(t, first)

	// Only an indirect import changes. Keep the entry point and URLs stable.
	dir := t.TempDir()
	if copyFSErr := os.CopyFS(dir, os.DirFS("assets")); copyFSErr != nil {
		t.Fatal(copyFSErr)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, root)
	body, err := root.ReadFile("audio.js")
	if err != nil {
		t.Fatal(err)
	}
	if writeFileErr := root.WriteFile("audio.js", append(body, "\nwindow.newPlayer = true"...), 0600); writeFileErr != nil {
		t.Fatal(writeFileErr)
	}
	revised, err := web.LoadAssets(os.DirFS(dir), ".")
	if err != nil {
		t.Fatal(err)
	}
	next, err := campfire.RoutesWithAssets(records, nil, revised)
	if err != nil {
		t.Fatal(err)
	}
	var deployed atomic.Bool
	handler := next.Handler
	next.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/deploy" {
			deployed.Store(true)
			w.WriteHeader(http.StatusNoContent)
		} else if deployed.Load() {
			handler.ServeHTTP(w, r)
		} else {
			first.ServeHTTP(w, r)
		}
	})
	runBrowser(t, next, "room-deployment", admin)
}

func TestRegistrationAssets(t *testing.T) {
	t.Parallel()
	app, err := campfire.Routes(sqlite.Wrap(testapp.Database(t)))
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "https://campfire.example")
	image := client.Get("/assets/lanyard.svg", 200)
	digest := sha256.Sum256(image.Body.Bytes())
	path := fmt.Sprintf("/assets/lanyard-%x.svg", digest[:12])
	if !strings.Contains(client.Get("/first_run", 200).Body.String(), `src="`+path+`"`) {
		t.Fatal("missing signup illustration", path)
	}
	version := client.Get(path, 200)
	if version.Body.String() != image.Body.String() || !strings.Contains(version.Header().Get("Cache-Control"), "immutable") {
		t.Fatal("fingerprinted image", version.Header())
	}
	for _, path := range []string{"/assets/signup.css", "/assets/avatar-preview.js"} {
		file := client.Get(path, 200)
		tag := file.Header().Get("ETag")
		if tag == "" || file.Header().Get("Cache-Control") != "public, no-cache" {
			t.Fatal(path, file.Header())
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		req.Header.Set("If-None-Match", tag)
		if hit := client.Do(req, 304); hit.Body.Len() != 0 || hit.Header().Get("ETag") != tag {
			t.Fatal(path, hit.Header())
		}
	}
}

// Keep one browser cache and serve all four combinations of old and new
// script and stylesheet. A form opened on the first instance must still work.
func TestBrowserAssetDeployment(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	first, err := campfire.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdownSockets(t, first)
	next, err := campfire.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	changed := fstest.MapFS{}
	for path, marker := range map[string]string{
		"assets/avatar-preview.js": "\ndocument.documentElement.dataset.preview='next'",
		"assets/signup.css":        "\n:root { --revision: next }",
	} {
		body, readFileErr := fs.ReadFile(os.DirFS("."), path)
		if readFileErr != nil {
			t.Fatal(readFileErr)
		}
		changed[path] = &fstest.MapFile{Data: append(body, marker...)}
	}
	revised, err := web.LoadAssets(changed, "assets")
	if err != nil {
		t.Fatal(err)
	}

	current, err := web.LoadAssets(os.DirFS("."), "assets")
	if err != nil {
		t.Fatal(err)
	}
	// A stylesheet's address changes with its contents. A script keeps its name and
	// the browser asks again.
	oldStyle, err := current.Path("signup.css")
	if err != nil {
		t.Fatal(err)
	}
	newStyle, err := revised.Path("signup.css")
	if err != nil || newStyle == oldStyle {
		t.Fatal(newStyle, err)
	}

	var stage, validated, images atomic.Uint32
	versions := map[string]uint32{"/assets/avatar-preview.js": 1, newStyle: 2}
	handler := next.Handler
	next.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/deploy" {
			stage.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if strings.HasPrefix(path, "/assets/lanyard-") {
			images.Add(1)
		}
		bit := versions[path]
		switch {
		case stage.Load() == 0:
			first.ServeHTTP(w, r)
		case stage.Load()&bit != 0:
			if r.Header.Get("If-None-Match") != "" {
				validated.Or(bit)
			}
			revised.ServeHTTP(w, r)
		case stage.Load()&2 != 0 && path == "/first_run" && r.Method == http.MethodGet:
			page := httptest.NewRecorder()
			handler.ServeHTTP(page, r)
			maps.Copy(w.Header(), page.Header())
			w.Header().Del("Content-Length")
			w.WriteHeader(page.Code)
			body := strings.ReplaceAll(page.Body.String(), oldStyle, newStyle)
			if _, err := io.WriteString(w, body); err != nil {
				t.Error(err)
			}
		default:
			handler.ServeHTTP(w, r)
		}
	})
	runBrowser(t, next, "assets")
	if images.Load() != 1 || validated.Load() != 1 {
		t.Fatalf("lanyard requests %d, revalidated script/style %02b", images.Load(), validated.Load())
	}
	if user, err := accounts.Users.Sole(t.Context(), records); err != nil || user.Name != "Ada" {
		t.Fatal("signup from original tab", err)
	}
}
