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
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

// Measure explicit reload on navigation. Only the templates are editable.
// No file watcher, asset requests or database setup on the timed path.
func TestBrowserRoomReload(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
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

// Reload during the first session query. The first request must render
// the previous tree. The same validator must miss on the following GET.
func TestTimelineDuringReload(t *testing.T) {
	db := testdb.Postgres(t, os.DirFS("../db/migrate"))
	token, err := chat.FirstRun(t.Context(), db, chat.Registration{Name: "Ada", EmailAddress: "ada@example.org", Password: "test-password"}, chat.Device{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), "INSERT INTO messages(room_id, creator_id, body) VALUES (1,1,'hello')"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.CopyFS(root, files); err != nil {
		t.Fatal(err)
	}
	const marker = "next-revision"
	for _, name := range []string{string(timelineView), string(articleView.Entry)} {
		src, err := files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), append(src, "<span>"+marker+"</span>"...), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if err := messageViews.Reload(files); err != nil {
			t.Error(err)
		}
	})
	cfg := db.Config()
	var reload sync.Once
	var reloadErr error
	cfg.PrepareConn = func(context.Context, *pgx.Conn) (bool, error) {
		reload.Do(func() { reloadErr = messageViews.Reload(os.DirFS(root)) })
		return reloadErr == nil, reloadErr
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	app := Routes(pool)
	var tag string
	for i, want := range []struct{ status, markers int }{{200, 0}, {200, 2}, {304, 0}} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/rooms/1/messages", nil)
		r.AddCookie(&http.Cookie{Name: "session_token", Value: token})
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		tag = w.Header().Get("ETag")
		if w.Code != want.status || tag == "" || strings.Join(w.Header().Values("Cache-Control"), ",") != "private, no-cache" {
			t.Fatalf("request %d: status %d, tag %q, policy %q", i, w.Code, tag, w.Header().Values("Cache-Control"))
		}
		if n := strings.Count(w.Body.String(), marker); n != want.markers || (want.status == 304) != (w.Body.Len() == 0) {
			t.Fatalf("request %d: %d revision markers, %d bytes", i, n, w.Body.Len())
		}
	}
}
