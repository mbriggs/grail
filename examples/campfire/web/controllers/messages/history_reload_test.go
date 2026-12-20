package messages

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/db"
	accountweb "github.com/mbriggs/grail/examples/campfire/web/controllers/account"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/rooms"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
	_ "modernc.org/sqlite"
)

// Rooms load the shared metadata directly. Account and registration
// layouts reach it through shared/head. Both must use the pinned revision.
func TestDocumentHead(t *testing.T) {
	const room web.View[*rooms.RoomsController, string] = "shared/_appearance.html.grail"
	const settingsView web.View[*accountweb.AccountsController, string] = "layouts/application.html.grail"
	source, root := editableTemplates(t)
	views, err := web.LoadViews(source, room, settingsView)
	if err != nil {
		t.Fatal(err)
	}
	first := views.Snapshot()
	styles, err := fs.ReadFile(source, string(room))
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(string(styles), "colors.css", "next.css", 1)
	if writeFileErr := os.WriteFile(filepath.Join(root, string(room)), []byte(next), 0600); writeFileErr != nil {
		t.Fatal(writeFileErr)
	}
	if reloadErr := views.Reload(os.DirFS(root)); reloadErr != nil {
		t.Fatal(reloadErr)
	}
	const title = "R&D </title><em>Planning</em>"
	controller := new(accountweb.AccountsController)
	controller.Heading = title
	controller.Assets, err = web.LoadAssets(webtest.Files(t), "assets")
	if err != nil {
		t.Fatal(err)
	}
	for i, snapshot := range []*web.ViewSnapshot{first, views.Snapshot()} {
		metadata, err := room.Render(snapshot, new(rooms.RoomsController), title)
		if err != nil {
			t.Fatal(err)
		}
		head, err := settingsView.Render(snapshot, controller, "")
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"colors.css", "next.css"}[i]
		if !strings.Contains(string(head), string(metadata)) || strings.Count(string(head), "/assets/panels.css") != 1 ||
			!strings.Contains(string(metadata), "<title>R&amp;D &lt;/title&gt;&lt;em&gt;Planning&lt;/em&gt;</title>") ||
			!strings.Contains(string(metadata), "/assets/"+want) {
			t.Fatalf("expected shared title and %s in %s", want, head)
		}
	}
}

func timelineDB(t *testing.T) *sql.DB {
	t.Helper()
	db := testdb.SQLite(t, database.Migrations)
	if _, err := accounts.SetUp(t.Context(), db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'hello','test',1)"); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestTurboChangeRenderFailure(t *testing.T) {
	files := webtest.Files(t)
	ctx := t.Context()
	db := timelineDB(t)
	log := cable.SQLite{DB: db}
	destroy := func(controller *web.Controller, ctx context.Context) (web.Response, error) {
		var m MessagesController
		m.Controller = *controller
		m.DB, m.Paths, m.RoomID, m.format = db, "/rooms", 1, web.TurboStream
		m.ref = chat.MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
		return m.Destroy(ctx)
	}
	r := httptest.NewRequestWithContext(ctx, "DELETE", "/rooms/1/messages/1", nil)
	r.Header.Set("Accept", web.TurboStream)
	w := httptest.NewRecorder()
	w.Header().Set("Vary", "Origin")
	// Omit the remove entry. Rendering runs after DELETE and before broadcast.
	err := web.Dispatch(w, r, web.Controller{Views: web.MustLoadApplicationViews(files, missingRoomStream)}, destroy)
	if err == nil || !strings.Contains(err.Error(), string(helpers.RemovePost)) {
		t.Fatalf("expected missing removal template, got %v", err)
	}
	if w.Body.Len() != 0 || strings.Join(w.Header().Values("Vary"), ",") != "Origin" || w.Header().Get("Content-Type") != "" || w.Header().Get("Location") != "" {
		t.Fatal(w.Header(), w.Body)
	}
	web.Failure(w, r, err)
	if w.Code != 500 || strings.Contains(w.Body.String(), "turbo-stream") || strings.Contains(w.Body.String(), string(helpers.RemovePost)) {
		t.Fatal(w.Code, w.Body)
	}
	if post, findErr := chat.Messages.Find(ctx, db, 1); findErr != nil || post.Body != "hello" {
		t.Fatal("lost message", post, findErr)
	}
	if pos, headErr := log.Head(ctx, chat.Topic(1)); headErr != nil || pos != 0 {
		t.Fatal("published failed removal", pos, headErr)
	}

	w = httptest.NewRecorder()
	if dispatchErr := web.Dispatch(w, r, web.Controller{Views: web.MustLoadApplicationViews(files, helpers.RemovePost)}, destroy); dispatchErr != nil || w.Code != 200 || !strings.Contains(w.Body.String(), `action="remove" target="message_1"`) {
		t.Fatal(dispatchErr, w.Code, w.Body)
	}
	if _, findErr := chat.Messages.Find(ctx, db, 1); !errors.Is(findErr, sql.ErrNoRows) {
		t.Fatal("expected deletion", findErr)
	}
	events, err := log.Read(ctx, chat.Topic(1), 0, 2)
	if err != nil || len(events) != 1 || string(events[0].Payload) != w.Body.String() {
		t.Fatal("expected one matching broadcast", events, err)
	}
}

func editableTemplates(t *testing.T) (fs.FS, string) {
	t.Helper()
	source, err := fs.Sub(webtest.Files(t), "views")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.CopyFS(root, source); err != nil {
		t.Fatal(err)
	}
	return source, root
}

// An attachment is several partials deep and may never render during a
// visit. A request-only field there must still prevent publishing shared HTML.
func TestSharedMessageViews(t *testing.T) {
	files := webtest.Files(t)
	source, root := editableTemplates(t)
	const path = "messages/_attachment.html.grail"
	body, err := fs.ReadFile(source, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, path), append(body, "{{ view.UserID }}"...), 0600); err != nil {
		t.Fatal(err)
	}
	edited := os.DirFS(root)
	if _, err := web.LoadViews(edited, web.View[*MessagesController, chat.Post](path)); err != nil {
		t.Fatal("expected the controller to expose its user ID", err)
	}
	for _, entry := range []web.ViewBinding{helpers.MessageCard, helpers.AppendPost, helpers.ReplacePost} {
		views := web.MustLoadApplicationViews(files, entry)
		before := views.Snapshot()
		err := views.Reload(edited)
		if err == nil || !strings.Contains(err.Error(), path) || views.Snapshot() != before {
			t.Errorf("%v: expected rejection at %s and unchanged snapshot, got %v", entry, path, err)
		}
	}
}

type delayedCardStore struct {
	*cache.Memory[template.HTML]
	publish func() bool
	writes  int
}

func (s *delayedCardStore) Set(key string, body template.HTML, ttl time.Duration) bool {
	s.writes++
	if s.publish == nil {
		s.publish = func() bool { return s.Memory.Set(key, body, ttl) }
		return true
	}
	return s.Memory.Set(key, body, ttl)
}

// Complete the first cold write after the second request has cached a
// foreign edit. Neither the message ID nor its timestamp changed.
func TestLateMessageCard(t *testing.T) {
	db := timelineDB(t)
	store := &delayedCardStore{Memory: cache.NewMemory[template.HTML](1 << 20)}
	views := web.MustLoadApplicationViews(webtest.Files(t), helpers.MessageCard).Snapshot()
	render := func(want string) {
		t.Helper()
		posts, err := (chat.History{Room: 1, Viewer: 1}).Page(t.Context(), db)
		if err != nil || len(posts) != 1 || posts[0].PresentationKey() == "" {
			t.Fatal("expected one cacheable message", err)
		}
		body, err := helpers.MessageCard.Collection(views, store, posts, chat.Post.PresentationKey)
		if err != nil || !strings.Contains(string(body), want) {
			t.Fatalf("expected %q in %s: %v", want, body, err)
		}
	}
	render("hello")
	if store.publish == nil {
		t.Fatal("first card bypassed the cache")
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE messages SET body='edited elsewhere' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	render("edited elsewhere")
	if !store.publish() {
		t.Fatal("old card was never admitted")
	}
	render("edited elsewhere")
	if store.writes != 2 {
		t.Fatalf("expected a cache hit after two cold writes, got %d writes", store.writes)
	}
}

// Reload after dispatch pins its snapshot, before Index reads the page.
// The collection, cached card and nested presentation must change together.
func TestTimelineDuringReload(t *testing.T) {
	db := timelineDB(t)
	source, root := editableTemplates(t)
	views, err := web.LoadViews(source, messageList, helpers.MessageCard)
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
			var m MessagesController
			m.Controller = *controller
			m.DB, m.RoomID, m.UserID = db, 1, 1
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
