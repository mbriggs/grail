package web_test

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestVerifiedSignup(t *testing.T) {
	ctx := t.Context()
	secret := strings.Repeat("da", 32)
	t.Setenv("RESET_KEY", secret)
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	token, err := domain.SetUp(ctx, db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "correct horse"})
	if err != nil {
		t.Fatal(err)
	}
	invite, err := domain.Invitations.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	path := "/join/" + invite.Code
	verify := path + "/email_verification"
	const origin = "http://campfire.example"
	admin := webtest.New(t, app, origin)
	admin.SetCookie(&http.Cookie{Name: "session_token", Value: token})
	guest := webtest.New(t, app, origin)
	guest.Get(verify, 302)
	settings := url.Values{"_method": {"PATCH"}, "authenticity_token": {webtest.Token(t, admin.Get("/account/edit", 200))}, "account[verify_email_addresses]": {"0", "1"}}
	admin.Post("/account", settings, 302)
	rename := url.Values{"_method": {"PUT"}, "authenticity_token": settings["authenticity_token"], "account[name]": {"Team & Co"}}
	admin.Post("/account?account[verify_email_addresses]=0", rename, 302)
	for _, invalid := range []string{" ", "a\rb", "a\tb", strings.Repeat("é", 101)} {
		rename.Set("account[name]", invalid)
		admin.Post("/account", rename, 302)
		if !strings.Contains(admin.Get("/account/edit", 200).Body.String(), domain.ErrAccountName.Error()) {
			t.Fatal("missing validation error")
		}
	}
	rename["account[name]"] = []string{"first", "second"}
	admin.Post("/account", rename, 400)
	account, err := domain.Accounts.Find(ctx, db, 1)
	if err != nil || !account.VerifyEmailAddresses || account.Name != "Team & Co" {
		t.Fatal(account, err)
	}
	if got := guest.Get(path, 302).Header().Get("Location"); got != verify {
		t.Fatal(got)
	}
	guest.Get(path+"?verification_token=invalid", 302)
	guest.Get("/join/invalid/email_verification", 404)
	admin.Get(verify, 302)
	var message mailer.Message
	sender := domain.PasswordMailer{Origin: "https://campfire.example", From: "team@example.org", Deliver: func(_ context.Context, m mailer.Message) error { message = m; return nil }}
	links, err := domain.NewInvitationsByMail(secret)
	if err != nil {
		t.Fatal(err)
	}
	poll, err := sender.VerificationPoll(db, links)
	if err != nil {
		t.Fatal(err)
	}
	request := func(address, want string) {
		t.Helper()
		csrf := webtest.Token(t, guest.Get(verify, 200))
		guest.Post(verify, url.Values{"authenticity_token": {csrf}, "email_address": {address}}, 302)
		if !strings.Contains(guest.Get(verify, 200).Body.String(), want) {
			t.Fatalf("expected %q", want)
		}
	}
	drain := func(expected bool) {
		t.Helper()
		message = mailer.Message{}
		if ok, err := poll(ctx); err != nil || ok != expected {
			t.Fatal(ok, err)
		}
	}
	for _, bad := range []string{"a@example.org,b@example.org", "John <j@example.org>", "bogus"} {
		request(bad, "Enter an email")
		drain(false)
	}
	request("ADA@example.org", "Check your email")
	drain(true)
	if !strings.Contains(message.Body, "/session/new") || strings.Contains(message.Body, "verification_token") {
		t.Fatal("existing user received signup link")
	}
	request(" Grace@example.org ", "Check your email")
	drain(true)
	if message.Subject != "Finish joining Team & Co" {
		t.Fatal(message.Subject)
	}
	if len(message.To) != 1 || message.To[0].Address != "grace@example.org" {
		t.Fatal("wrong recipient")
	}
	_, link, ok := strings.Cut(message.Body, "https://campfire.example")
	if !ok || !strings.HasPrefix(link, path+"?verification_token=") {
		t.Fatal("missing link")
	}
	page := guest.Get(link, 200)
	if !strings.Contains(page.Body.String(), "grace@example.org") || page.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("unverified page")
	}
	guest.Post(link, url.Values{"authenticity_token": {webtest.Token(t, page)}, "user[email_address]": {"other@example.org"}, "user[name]": {"Grace"}, "user[password]": {"secret123456"}}, 302)
	user, err := domain.Users.Find(ctx, db, 2)
	if err != nil || user.EmailAddress != "grace@example.org" {
		t.Fatal("address substitution", err)
	}
	settings.Set("authenticity_token", webtest.Token(t, guest.Get("/rooms/1", 200)))
	settings.Set("account[verify_email_addresses]", "0")
	guest.Post("/account", settings, 403)
	guest = webtest.New(t, app, origin)
	for i := range 4 {
		if i == 3 {
			request("TEST@example.org", "Too many requests")
			break
		}
		request("test@example.org", "Check your email")
	}
	admin.Post("/account/join_code", url.Values{"authenticity_token": {webtest.Token(t, admin.Get("/account/edit", 200))}}, 302)
	for range 3 {
		drain(true)
		if len(message.To) > 0 {
			t.Fatal("stale mail")
		}
	}
	drain(false)
	guest.Get(link, 404)
	next, err := domain.Invitations.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	guest.Get(strings.Replace(link, path, "/join/"+next.Code, 1), 302)
}
