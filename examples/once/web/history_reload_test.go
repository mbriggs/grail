package web

import (
	"context"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
)

// Rooms load the shared metadata directly. Account and registration
// layouts reach it through shared/head. Both must use the pinned revision.
func TestDocumentHead(t *testing.T) {
	const room web.View[*Rooms, string] = "shared/_appearance.html.grail"
	const account web.View[*Account, string] = "shared/_head.html.grail"
	source := fstest.MapFS{}
	for _, path := range []string{string(room), string(account)} {
		data, err := files.ReadFile("templates/" + path)
		if err != nil {
			t.Fatal(err)
		}
		source[path] = &fstest.MapFile{Data: data}
	}
	views, err := web.LoadViews(source, room, account)
	if err != nil {
		t.Fatal(err)
	}
	first := views.Snapshot()
	styles := source[string(room)]
	styles.Data = []byte(strings.Replace(string(styles.Data), "colors.css", "next.css", 1))
	if err := views.Reload(source); err != nil {
		t.Fatal(err)
	}
	const title = "R&D </title><em>Planning</em>"
	for i, snapshot := range []*web.ViewSnapshot{first, views.Snapshot()} {
		metadata, err := room.Render(snapshot, new(Rooms), title)
		if err != nil {
			t.Fatal(err)
		}
		head, err := account.Render(snapshot, new(Account), title)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"colors.css", "next.css"}[i]
		if !strings.Contains(string(head), string(metadata)) ||
			!strings.Contains(string(metadata), "<title>R&amp;D &lt;/title&gt;&lt;em&gt;Planning&lt;/em&gt;</title>") ||
			!strings.Contains(string(metadata), "/assets/"+want) {
			t.Fatalf("expected shared title and %s in %s", want, head)
		}
	}
}

// Reload after dispatch pins its snapshot, before Index reads the page.
// The collection, cached card and nested presentation must change together.
func TestTimelineDuringReload(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	if _, err := accounts.SetUp(t.Context(), db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'hello','test',1)"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	source, err := fs.Sub(files, "templates")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(root, source); err != nil {
		t.Fatal(err)
	}
	views, err := web.LoadViews(source, messageList, messageCard)
	if err != nil {
		t.Fatal(err)
	}
	var tag string
	check := func(status, markers int, reload fs.FS) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/rooms/1/messages", nil)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		err := web.Dispatch(w, req, web.Controller{Views: views}, func(controller *web.Controller, ctx context.Context) (web.Response, error) {
			var m Messages
			m.Controller = *controller
			m.DB, m.roomID, m.UserID = db, 1, 1
			if reload != nil {
				if err := m.Views.Reload(reload); err != nil {
					return nil, err
				}
			}
			return m.Index(ctx)
		})
		got := w.Header().Get("ETag")
		if err != nil || w.Code != status || got == "" || (got == tag) != (status == 304) ||
			(w.Body.Len() == 0) != (status == 304) || strings.Count(w.Body.String(), "next-revision") != markers {
			t.Fatalf("status %d, tag %q, body %s: %v", w.Code, got, w.Body, err)
		}
		tag = got
	}
	check(200, 0, nil)
	for i, name := range []string{"index", "_message", "_presentation"} {
		path := "messages/" + name + ".html.grail"
		data, err := fs.ReadFile(source, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), append(data, "<span>next-revision</span>"...), 0600); err != nil {
			t.Fatal(err)
		}
		check(304, 0, os.DirFS(root))
		check(200, i+1, nil)
		check(304, 0, nil)
	}
	check(304, 0, source)
	check(200, 0, nil)
}
