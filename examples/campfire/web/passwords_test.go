package web_test

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPasswordRecovery(t *testing.T) {
	ctx := t.Context()
	secret := strings.Repeat("ab", 32)
	t.Setenv("RESET_KEY", secret)
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	token, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "first secret"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "https://other.example")
	const newPath = "/session/password_resets/new"
	request := func(email string) {
		csrf := webtest.Token(t, client.Get(newPath, 200))
		w := client.Post("/session/password_resets", url.Values{"email_address": {email}, "authenticity_token": {csrf}}, 302)
		if got := w.Header().Get("Location"); got != newPath {
			t.Fatal(got)
		}
		if !strings.Contains(client.Get(newPath, 200).Body.String(), "Check your email") {
			t.Fatal("missing notice")
		}
	}
	links, err := accounts.NewMailLinks(secret)
	if err != nil {
		t.Fatal(err)
	}
	var delivery mailer.Message
	worker := accounts.AccountMailer{Origin: "https://campfire.example", From: "Campfire <noreply@example.org>", Deliver: func(ctx context.Context, m mailer.Message) error { delivery = m; return nil }}
	poll, err := worker.Poll(db, links)
	if err != nil {
		t.Fatal(err)
	}
	request("nobody@example.org")
	if ok, err := poll(ctx); ok || err != nil {
		t.Fatal(ok, err)
	}
	request("ADA@example.org")
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if delivery.From.Name != "Campfire" || len(delivery.To) != 1 || delivery.To[0].Address != "ada@example.org" {
		t.Fatal("wrong recipient")
	}
	_, tail, ok := strings.Cut(delivery.Body, "https://campfire.example/session/password_resets/")
	if !ok {
		t.Fatal("wrong origin or path")
	}
	path := "/session/password_resets/" + strings.TrimSpace(strings.Split(tail, "\n")[0])
	checkAccountMail(t, delivery, "noreply@example.org", "ada@example.org", "Reset your password", "https://campfire.example"+path)
	if !strings.Contains(delivery.Body, "This link will work for 15 minutes.") {
		t.Fatal("missing reset lifetime")
	}
	checkResetRejection(t, client, db, path)
	edit := client.Get(path, 200)
	if edit.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("missing referrer policy")
	}
	if !strings.Contains(edit.Body.String(), `name="email_address" value="ada@example.org" autocomplete="username" hidden`) {
		t.Fatal("password manager did not receive the verified username")
	}
	values := url.Values{"email_address": {"other@example.org"}, "password": {"new passphrase"}, "_method": {"PATCH"}, "authenticity_token": {webtest.Token(t, edit)}}
	invalid := url.Values{"password": {"   "}, "_method": {"PUT"}, "authenticity_token": {webtest.Token(t, edit)}}
	if w := client.Post(path, invalid, 422); w.Header().Get("Referrer-Policy") != "no-referrer" || !strings.Contains(w.Body.String(), "ada@example.org") {
		t.Fatal("missing referrer policy or verified username on invalid password")
	}
	if got := client.Post(path, values, 302).Header().Get("Location"); got != "/" {
		t.Fatal(got)
	}
	client.Get("/rooms/1", 200)
	if _, err := accounts.Resume(ctx, db, token); !errors.Is(err, accounts.ErrUnauthorized) {
		t.Fatal("old session survived")
	}
	if got := client.Get(path, 302).Header().Get("Location"); got != newPath {
		t.Fatal("reused link")
	}
	if !strings.Contains(client.Get(newPath, 200).Body.String(), "expired") {
		t.Fatal("missing expiry notice")
	}
	if _, err := accounts.SignIn(ctx, db, "ada@example.org", "new passphrase", ""); err != nil {
		t.Fatal(err)
	}
}

func checkResetRejection(t *testing.T, client *webtest.Session, db *sql.DB, path string) {
	t.Helper()
	const prefix = "/session/password_resets/"
	client.Get(prefix+"invalid", 302)
	if _, err := db.Exec("UPDATE users SET status='deactivated'"); err != nil {
		t.Fatal(err)
	}
	client.Get(path, 302)
	if _, err := db.Exec("UPDATE users SET status='active'"); err != nil {
		t.Fatal(err)
	}
	csrf := webtest.Token(t, client.Get(path, 200))
	checkLinkFailure(t, db, client, path, prefix+"{token}", url.Values{
		"authenticity_token": {csrf}, "_method": {"PATCH"}, "password": {"attempted password"},
	}, strings.TrimPrefix(path, prefix))
}

func TestResetAccess(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	t.Setenv("RESET_KEY", "")
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/session/password_resets"
	const origin = "https://campfire.example"
	webtest.New(t, app, origin).Get(path+"/new", 404)
	secret := strings.Repeat("ac", 32)
	t.Setenv("RESET_KEY", secret)
	t.Setenv("SMTP_ENABLED", "false")
	app, err = web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	webtest.New(t, app, origin).Get(path+"/new", 404)
	t.Setenv("SMTP_ENABLED", "")
	app, err = web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, origin)
	if client.Get(path+"/new", 302).Header().Get("Location") != "/first_run" {
		t.Fatal("expected first run")
	}
	token, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "initial secret"})
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"status='banned'", "status='deactivated'", "status='active',role='bot'"} {
		const sidebar = "/users/me/sidebar"
		browser := signedIn(t, app, token)
		browser.Get(sidebar, 200)
		if _, err := db.Exec("UPDATE users SET " + change); err != nil {
			t.Fatal(err)
		}
		if got := browser.Get(sidebar, 302).Header().Get("Location"); got != "/session/new?return_to="+url.QueryEscape(sidebar) {
			t.Fatalf("%s redirected to %q", change, got)
		}
		if _, err := accounts.Resume(ctx, db, token); !errors.Is(err, accounts.ErrUnauthorized) {
			t.Fatal("session still usable", change)
		}
		if err := accounts.RequestReset(ctx, db, "ada@example.org"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE users SET status='active',role='member'"); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM grail_jobs_pending").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	for i, address := range []string{"ada@example.org", " ADA@example.org ", "ada@example.org", "Ada@example.org"} {
		csrf := webtest.Token(t, client.Get(path+"/new", 200))
		client.Post(path, url.Values{"email_address": {address}, "authenticity_token": {csrf}}, 302)
		notice := client.Get(path+"/new", 200).Body.String()
		if strings.Contains(notice, "Too many requests") != (i == 3) {
			t.Fatal(notice)
		}
	}
	if err := db.QueryRow("SELECT count(*) FROM grail_jobs_pending").Scan(&count); err != nil || count != 3 {
		t.Fatal(count, err)
	}
}
