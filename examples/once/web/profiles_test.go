package web_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestProfileCredentials(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	var avatar bytes.Buffer
	if err := png.Encode(&avatar, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	token, err := domain.SetUp(ctx, db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "correct horse", Avatar: avatar.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	other, err := domain.SignIn(ctx, db, "ada@example.org", "correct horse", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: "session_token", Value: token}
	client := webtest.New(t, app, "http://campfire.example")
	client.SetCookie(cookie)
	req := httptest.NewRequest("GET", "/cable", nil)
	req.AddCookie(cookie)
	conn, err := app.Sockets.Connect(req)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Remote.Close()
	const path = "/users/me/profile"
	const photo = "/users/me/avatar"
	webtest.New(t, app, "http://campfire.example").Get(photo, 302)
	response := client.Get(photo, 200)
	if response.Header().Get("Content-Type") != "image/png" || !bytes.Equal(response.Body.Bytes(), avatar.Bytes()) {
		t.Fatal("wrong avatar")
	}
	client.Post(photo, url.Values{"_method": {"DELETE"}, "authenticity_token": {webtest.Token(t, client.Get(path, 200))}}, 302)
	client.Get(photo, 404)
	update := func(fields url.Values, status int) {
		t.Helper()
		fields.Set("authenticity_token", webtest.Token(t, client.Get(path, 200)))
		fields.Set("_method", "PATCH")
		client.Post(path, fields, status)
	}
	update(url.Values{"user[role]": {"bot"}}, 400)
	update(url.Values{"user[bio]": {"Hello <world>"}, "user[role]": {"bot"}}, 302)
	page := client.Get(path, 200).Body.String()
	if !strings.Contains(page, "Hello &lt;world&gt;") || !strings.Contains(page, "✓") || strings.Contains(client.Get(path, 200).Body.String(), "✓") {
		t.Fatal("expected saved bio and one save notice")
	}
	upload := func(values url.Values, status int) {
		t.Helper()
		values.Set("authenticity_token", webtest.Token(t, client.Get(path, 200)))
		values.Set("_method", "PATCH")
		client.Do(webtest.Multipart(t, path, values, webtest.File{Field: "user[avatar]", Name: "avatar.png", Data: avatar.Bytes()}), status)
	}
	upload(url.Values{"user[bio]": {"one", "two"}}, 400)
	client.Get(photo, 404)
	upload(url.Values{}, 302)
	client.Get(photo, 200)
	page = client.Get(path, 200).Body.String()
	if !strings.Contains(page, "Hello &lt;world&gt;") || !strings.Contains(page, "It may take up to 30 minutes") || strings.Contains(client.Get(path, 200).Body.String(), "It may take up to 30 minutes") {
		t.Fatal("expected unchanged bio and one avatar notice")
	}
	update(url.Values{"user[email_address]": {"wrong@example.org"}, "user[name]": {"Bad"}}, 302)
	update(url.Values{"user[password]": {"wrong"}, "user[password_challenge]": {"wrong"}}, 302)
	u, err := domain.Users.Find(ctx, db, 1)
	if err != nil || u.Name != "Ada" || u.Email() != "ada@example.org" || u.Role != "administrator" {
		t.Fatal("unauthorized change", err)
	}
	if _, err := domain.Resume(ctx, db, other); err != nil {
		t.Fatal(err)
	}
	change := url.Values{"user[password]": {"second password"}, "user[password_challenge]": {"correct horse"}, "user[email_address]": {"NEW@example.org"}}
	if _, err := db.Exec("CREATE TRIGGER fail_session BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'failure'); END"); err != nil {
		t.Fatal(err)
	}
	update(change, 500)
	if _, err := domain.Resume(ctx, db, other); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TRIGGER fail_session"); err != nil {
		t.Fatal(err)
	}
	update(change, 302)
	if !strings.Contains(client.Get(path, 200).Body.String(), "new@example.org") {
		t.Fatal("missing updated address")
	}
	for _, old := range []string{token, other} {
		if _, err := domain.Resume(ctx, db, old); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatal("old session survived", err)
		}
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	msg, err := conn.Remote.Next(wait)
	if err != nil || msg.Position != 1 || !strings.Contains(string(msg.Payload), "disconnect") {
		t.Fatal("missing or premature disconnect", err)
	}
	if !errors.Is(conn.Check(ctx), actioncable.ErrUnauthorized) {
		t.Fatal("stale connection")
	}
	update(url.Values{"user[email_address]": {""}}, 302)
	if u, err := domain.Users.Find(ctx, db, 1); err != nil || u.Email() != "new@example.org" {
		t.Fatal("address cleared without a password", err)
	}
	update(url.Values{"user[email_address]": {""}, "user[password_challenge]": {"second password"}}, 302)
	if u, err := domain.Users.Find(ctx, db, 1); err != nil || u.EmailAddress != nil {
		t.Fatal("blank address should persist as NULL", err)
	}
	update(url.Values{"user[email_address]": {"ada@example.org"}, "user[password_challenge]": {"second password"}}, 302)
	if u, err := domain.Users.Find(ctx, db, 1); err != nil || u.Email() != "ada@example.org" {
		t.Fatal("could not restore address", err)
	}
}
