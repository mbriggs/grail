package web

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grail/examples/campfire/chat"
)

// Measure explicit reload on navigation. Only the templates are editable.
// No file watcher, asset requests or database setup on the timed path.
func TestBrowserRoomReload(t *testing.T) {
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		t.Skip("set GRAIL_PLAYWRIGHT for room template reloads")
	}
	root := t.TempDir()
	src, err := fs.Sub(files, "templates")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(root, "templates"), src); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := messageViews.Reload(files); err != nil {
			t.Fatal(err)
		}
	}()
	p := roomFixture(chat.PageSize)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		err := messageViews.Reload(os.DirFS(root))
		if err != nil && !strings.Contains(err.Error(), "templates/room.html.grail:") {
			t.Error(err)
		}
		body, renderErr := p.roomHTML(p.Token)
		if renderErr != nil {
			t.Error(renderErr)
			http.Error(w, "render failed", 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
		}
		_, _ = w.Write([]byte(body))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/reload.mjs", server.URL, filepath.Join(root, string(roomView)))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("reload: %v\n%s", err, out)
	}
	t.Log(string(out))
}
