package web_test

import (
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBotAdministration(t *testing.T) {
	db, admin, member := twoReaders(t)
	ctx := t.Context()
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/account/bots"
	const origin = "http://campfire.example"
	client := webtest.New(t, app, origin)
	client.Get(path, 302)
	client.SetCookie(&http.Cookie{Name: "session_token", Value: admin})
	csrf := webtest.Token(t, client.Get(path+"/new", 200))
	fields := url.Values{"authenticity_token": {csrf}, "user[name]": {"Bender"}, "user[role]": {"administrator"}}
	client.Post(path, url.Values{"user[name]": {"Bender"}}, 403)
	bad := webtest.File{Field: "user[avatar]", Name: "bad.png", Data: []byte("invalid")}
	if got := client.Do(webtest.Multipart(t, path, fields, bad), 302).Header().Get("Location"); got != path+"/new" {
		t.Fatal(got)
	}
	if !strings.Contains(client.Get(path+"/new", 200).Body.String(), "Avatar is too large") {
		t.Fatal("missing alert")
	}
	if got := client.Post(path, fields, 302).Header().Get("Location"); got != path {
		t.Fatal(got)
	}
	key, err := domain.BotCredentials.Find(ctx, db, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO rooms(name,type,creator_id) VALUES('Private','Rooms::Direct',1);
 INSERT INTO memberships(room_id,user_id) VALUES(last_insert_rowid(),3)`); err != nil {
		t.Fatal(err)
	}
	page := client.Get(path, 200)
	text := html.UnescapeString(page.Body.String())
	if page.Header().Get("Cache-Control") != "no-store" || strings.Contains(text, "Private") || strings.Count(text, "curl -") != 8 {
		t.Fatal("unexpected bot directory")
	}
	for _, cmd := range []string{"curl -d 'Hello!' " + origin + "/rooms/1/" + key.Key() + "/messages", "curl -H 'Authorization: Bearer " + key.Key() + "' -d 'Hello!' " + origin + "/rooms/1/bot/messages"} {
		if !strings.Contains(text, cmd) {
			t.Fatal("missing room command")
		}
	}
	client.Get(path+"/2/edit", 404)
	fields.Set("_method", "PATCH")
	client.Do(webtest.Multipart(t, path+"/3", fields, bad), 302)
	if !strings.Contains(client.Get(path+"/3/edit", 200).Body.String(), "Avatar is too large") {
		t.Fatal("missing edit alert")
	}
	client.SetCookie(&http.Cookie{Name: "session_token", Value: member})
	csrf = webtest.Token(t, client.Get("/users/me/profile", 200))
	fields.Set("authenticity_token", csrf)
	for _, target := range []string{path, path + "/new", path + "/3/edit"} {
		client.Get(target, 403)
	}
	client.Post(path+"/3/key", fields, 403)
	client.Post(path+"/3", fields, 403)
	fields.Set("_method", "DELETE")
	client.Post(path+"/3", fields, 403)
	fields.Del("_method")
	client.Post(path, fields, 403)
	if _, err := domain.AuthenticateBot(ctx, db, key.Key()); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserBots(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, _ := twoReaders(t)
	poll := domain.Webhooks(db, 1<<20, web.RenderCreation())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat":
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "Ready for deployment")
		case "/poll":
			if ok, err := poll(r.Context()); err != nil || !ok {
				http.Error(w, "no pending webhook", 500)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	runRoomBrowser(t, db, "bots", admin, server.URL)
}
