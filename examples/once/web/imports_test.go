package web_test

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web/webtest"
)

const importsPath = "/account/imports"

func TestImportAdministration(t *testing.T) {
	db, admin, member := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	client := webtest.New(t, app, "http://once.test")
	client.Get(importsPath+"/new", 302)
	client.SetCookie(&http.Cookie{Name: "session_token", Value: admin})
	csrf := webtest.Token(t, client.Get(importsPath+"/new", 200))
	fields := url.Values{"authenticity_token": {csrf}}
	bad := webtest.File{Field: "import[export]", Name: "bad.json", Data: []byte("bad")}
	client.Post(importsPath, fields, 400)
	client.Do(webtest.Multipart(t, importsPath, fields, bad, bad), 400)
	client.Get(importsPath+"/999", 404)
	const show = importsPath + "/1"
	for range 2 {
		if loc := client.Do(webtest.Multipart(t, importsPath, fields, bad), 302).Header().Get("Location"); loc != show {
			t.Fatal(loc)
		}
	}
	if loc := client.Get(importsPath+"/new", 302).Header().Get("Location"); loc != show {
		t.Fatal(loc)
	}
	if p := client.Get(show, 200); !strings.Contains(p.Body.String(), "Reading the export") || p.Header().Get("Refresh") == "" {
		t.Fatal(p.Body.String())
	}
	poll := domain.ImportJobs(db, 1024)
	if worked, err := poll(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	p := client.Get(show, 200)
	if !strings.Contains(html.UnescapeString(p.Body.String()), "This isn't a Slack or Discord export") || p.Header().Get("Refresh") != "" {
		t.Fatal(p.Body.String())
	}
	for range 2 {
		if loc := client.Post(show+"/retry", fields, 302).Header().Get("Location"); loc != show {
			t.Fatal(loc)
		}
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM grail_jobs_pending WHERE queue='campfire.import'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := db.Exec("UPDATE import_runs SET updated_at=0"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(client.Get(show, 200).Body.String(), "stopped making progress") {
		t.Fatal("missing stalled retry")
	}
	client.SetCookie(&http.Cookie{Name: "session_token", Value: member})
	fields.Set("authenticity_token", webtest.Token(t, client.Get("/users/me/profile", 200)))
	client.Get(show, 403)
	client.Get(importsPath+"/new", 403)
	client.Post(show+"/retry", fields, 403)
	client.Do(webtest.Multipart(t, importsPath, fields, bad), 403)
}

func TestImportUpload(t *testing.T) {
	db, admin, member := twoReaders(t)
	t.Setenv("MAX_ATTACHMENT_SIZE", "1MB")
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "http://once.test")
	archive := `{"channel":{"id":"100","name":"Ship"},"messages":[]}` + strings.Repeat(" ", 2<<20)
	submit := func(path, csrf string, code int, read bool) {
		t.Helper()
		b := strings.NewReader(archive)
		r := httptest.NewRequest("POST", path, b)
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-CSRF-Token", csrf)
		client.Do(r, code)
		if (b.Len() == 0) != read || (!read && b.Len() != len(archive)) {
			t.Fatal("remaining bytes", b.Len())
		}
	}
	client.SetCookie(&http.Cookie{Name: "session_token", Value: member})
	submit(importsPath, webtest.Token(t, client.Get("/users/me/profile", 200)), 403, false)
	client.SetCookie(&http.Cookie{Name: "session_token", Value: admin})
	csrf := webtest.Token(t, client.Get(importsPath+"/new", 200))
	submit(importsPath, "", 403, false)
	submit("/rooms/1/messages", csrf, 413, false)
	submit(importsPath, csrf, 302, true)
	submit(importsPath, csrf, 302, false)
	if worked, err := domain.ImportJobs(db, 1024)(t.Context()); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if loc := client.Get(importsPath+"/1", 302).Header().Get("Location"); loc != "/rooms/1" {
		t.Fatal(loc)
	}
}

func TestBrowserImports(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, _ := twoReaders(t)
	poll := domain.ImportJobs(db, 1024)
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, err := poll(r.Context()); !ok || err != nil {
			t.Errorf("import poll %v %v", ok, err)
			w.WriteHeader(500)
		}
	}))
	defer worker.Close()
	runRoomBrowser(t, db, "imports", admin, worker.URL)
}

func TestImportSubscription(t *testing.T) {
	db, admin, member := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	subscribe := func(token string) (actioncable.Channel, error) {
		req := httptest.NewRequestWithContext(ctx, "GET", "/cable", nil)
		req.AddCookie(&http.Cookie{Name: "session_token", Value: token})
		conn, err := app.Sockets.Connect(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(conn.Remote.Close)
		return conn.Channels["ImportsChannel"](ctx, nil)
	}
	if _, err := subscribe(member); !errors.Is(err, actioncable.ErrReject) {
		t.Fatal(err)
	}
	ch, err := subscribe(admin)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	log := cable.SQLite{DB: db}
	if _, err := log.Broadcast(ctx, domain.ImportTopic, []byte("refresh")); err != nil {
		t.Fatal(err)
	}
	// Revoke after a committed notification but before it reaches the socket.
	if _, err := db.Exec("UPDATE users SET role='member' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	err = ch.Stream(ctx, func(context.Context, any) error {
		t.Fatal("demoted administrator received a refresh")
		return nil
	})
	if !errors.Is(err, actioncable.ErrReject) {
		t.Fatal(err)
	}
}
