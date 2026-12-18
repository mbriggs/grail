package web_test

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestFirstRun(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	h, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	s := webtest.New(t, h, "https://campfire.example")
	if got := s.Get("/", 302).Header().Get("Location"); got != "/session/new" {
		t.Fatal(got)
	}
	if got := s.Get("/session/new", 302).Header().Get("Location"); got != "/first_run" {
		t.Fatal(got)
	}
	fields := url.Values{"user[name]": {"Ada"}, "user[email_address]": {"ADA@example.org"}, "user[password]": {"secret123456"}, "account[name]": {"Other"}, "user[role]": {"bot"}}
	fields.Set("authenticity_token", webtest.Token(t, s.Get("/first_run", 200)))
	rejectOversizedAvatar(t, s, "/first_run", fields)
	req := webtest.Multipart(t, "/first_run", fields, webtest.File{Field: "user[avatar]", Name: "bad.png", Data: []byte("not a picture")})
	if got := s.Do(req, 302).Header().Get("Location"); got != "/first_run" {
		t.Fatal(got)
	}
	page := s.Get("/first_run", 200)
	if !strings.Contains(page.Body.String(), "Avatar is too large") {
		t.Fatal(page.Body.String())
	}
	if strings.Contains(s.Get("/first_run", 200).Body.String(), "Avatar is too large") {
		t.Fatal("flash persisted after display")
	}
	fields.Set("authenticity_token", webtest.Token(t, page))
	if got := s.Post("/first_run", fields, 302).Header().Get("Location"); got != "/" {
		t.Fatal(got)
	}
	if got := s.Get("/first_run", 302).Header().Get("Location"); got != "/" {
		t.Fatal(got)
	}
	if got := s.Get("/", 302).Header().Get("Location"); got != "/rooms/1" {
		t.Fatal(got)
	}
	if got := s.Get("/rooms/1", 200).Body.String(); !strings.Contains(got, "All Talk") {
		t.Fatal(got)
	}
	var count int
	err = db.QueryRow(`SELECT count(*) FROM accounts,users u JOIN rooms r ON r.creator_id=u.id
 JOIN memberships m ON m.room_id=r.id AND m.user_id=u.id JOIN sessions s ON s.user_id=u.id
 WHERE accounts.name='Campfire' AND u.role='administrator' AND u.name='Ada' AND u.email_address='ada@example.org'
 AND r.type='Rooms::Open' AND r.name='All Talk' AND m.involvement='mentions'`).Scan(&count)
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func rejectOversizedAvatar(t *testing.T, client *webtest.Session, path string, fields url.Values) {
	t.Helper()
	data, err := os.ReadFile("testdata/oversized.png")
	if err != nil {
		t.Fatal(err)
	}
	req := webtest.Multipart(t, path, fields, webtest.File{Field: "user[avatar]", Name: "oversized.png", Data: data})
	if got := client.Do(req, 302).Header().Get("Location"); got != path {
		t.Fatal(got)
	}
	if !strings.Contains(client.Get(path, 200).Body.String(), "Avatar is too large or can&#39;t be read") {
		t.Fatal("missing oversized avatar alert")
	}
}

func TestRegistrationFields(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "https://campfire.example")
	for _, key := range []string{"user[name]", "user[email_address]", "user[password]"} {
		fields := url.Values{"user[name]": {"Ada"}, "user[email_address]": {"ada@example.org"}, "user[password]": {"secret123456"}}
		fields.Set("authenticity_token", webtest.Token(t, client.Get("/first_run", 200)))
		req := webtest.Multipart(t, "/first_run", fields, webtest.File{Field: key, Name: "extra"})
		if got := client.Do(req, 302).Header().Get("Location"); got != "/first_run" {
			t.Fatalf("file under %s accepted: %s", key, got)
		}
		fields.Add(key, fields.Get(key))
		if got := client.Post("/first_run", fields, 302).Header().Get("Location"); got != "/first_run" {
			t.Fatalf("repeated %s accepted: %s", key, got)
		}
	}
}
