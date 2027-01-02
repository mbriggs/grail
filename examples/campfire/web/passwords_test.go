package web_test

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPasswordRecovery(t *testing.T) {
	t.Run("direct", func(t *testing.T) { passwordRecovery(t, "/") })
	t.Run("from room", func(t *testing.T) { passwordRecovery(t, "/rooms/1?tab=one%20two&filter=all") })
}

func passwordRecovery(t *testing.T, target string) {
	ctx := t.Context()
	secret := strings.Repeat("ab", 32)
	t.Setenv("RESET_KEY", secret)
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "first secret"})
	if err != nil {
		t.Fatal(err)
	}
	pool, queries := testdb.SQLiteStatements(t, db)
	app, err := web.Routes(sqlite.Wrap(pool))
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "https://other.example")
	if target != "/" {
		client.Get(target, 302)
	}
	const newPath = "/session/password_resets/new"
	request := func(email string) {
		t.Helper()
		csrf := client.GetToken(newPath)
		queries()
		w := client.Post("/session/password_resets", url.Values{"email_address": {email}, "authenticity_token": {csrf}}, 302)
		got := queries()
		if len(got) != 4 || !strings.Contains(got[0], `FROM "bans"`) || got[1] != "BEGIN" || !strings.HasPrefix(got[2], "INSERT INTO grail_jobs_pending(") || got[3] != "COMMIT" {
			t.Fatalf("expected an address lookup and one committed job, and no sign of who has an account\n%s", strings.Join(got, "\n"))
		}
		if got := w.Header().Get("Location"); got != newPath {
			t.Fatal(got)
		}
		body := client.Get(newPath, 200).Body.String()
		if strings.Count(body, "Check your email") != 1 || !controllertest.HasTag(body, "img", "src", "/assets/check.svg") {
			t.Fatal("expected a checkmark and a single notice")
		}
		if again := client.Get(newPath, 200).Body.String(); strings.Contains(again, "/assets/check.svg") || strings.Contains(again, "Check your email") {
			t.Fatal("confirmation survived a reload")
		}
	}
	links, err := accounts.NewMailLinks(secret)
	if err != nil {
		t.Fatal(err)
	}
	var delivery mailer.Message
	worker := accounts.AccountMailer{Origin: "https://campfire.example", From: "Campfire <noreply@example.org>", Deliver: func(ctx context.Context, m mailer.Message) error { delivery = m; return nil }}
	poll, err := worker.Poll(records, links)
	if err != nil {
		t.Fatal(err)
	}
	// A file with the same name as the text field must not enqueue mail.
	mixed := url.Values{"email_address": {"ada@example.org"}, "authenticity_token": {client.GetToken(newPath)}}
	badEmail := webtest.Multipart(t, "/session/password_resets", mixed, webtest.File{Field: "email_address", Name: "extra"})
	if page := client.Do(badEmail, 400); !strings.Contains(page.Body.String(), "<strong>Campfire</strong>") {
		t.Fatal("missing account name on rejected request")
	}
	// Both requests run the same statements. Only the worker finds out who exists.
	request("nobody@example.org")
	if ok, err := poll(ctx); !ok || err != nil || len(delivery.To) != 0 {
		t.Fatal(ok, err, delivery.To)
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
	t.Run("mail disabled with outstanding link", func(t *testing.T) {
		t.Setenv("SMTP_ENABLED", "false")
		disabled, err := web.Routes(records)
		if err != nil {
			t.Fatal(err)
		}
		guest := webtest.New(t, disabled, "https://campfire.example")
		login := guest.Get("/session/new", 200)
		if strings.Contains(login.Body.String(), newPath) {
			t.Fatal("disabled reset link still visible")
		}
		csrf := webtest.Token(t, login)
		guest.Get(newPath, 404)
		guest.Get(path, 404)
		guest.Post("/session/password_resets", url.Values{"authenticity_token": {csrf}, "email_address": {"ada@example.org"}}, 404)
		guest.Post(path, url.Values{"authenticity_token": {csrf}, "_method": {"PATCH"}, "password": {"unexpected change"}}, 404)
		if ok, err := poll(ctx); ok || err != nil {
			t.Fatal("disabled request queued mail", err)
		}
	})
	checkResetRejection(t, client, db, path)
	edit := client.Get(path, 200)
	if edit.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("missing referrer policy")
	}
	if !controllertest.HasTag(edit.Body.String(), "input", "name", "email_address", "value", "ada@example.org", "autocomplete", "username", "hidden", "hidden") {
		t.Fatal("password manager did not receive the verified username")
	}
	values := url.Values{"email_address": {"other@example.org"}, "password": {"new passphrase"}, "_method": {"PATCH"}, "authenticity_token": {webtest.Token(t, edit)}}
	badPassword := webtest.Multipart(t, path, values, webtest.File{Field: "password", Name: "extra"})
	if page := client.Do(badPassword, 422); !strings.Contains(page.Body.String(), "<strong>Campfire</strong>") {
		t.Fatal("missing account name on rejected password")
	}
	invalid := url.Values{"password": {"   "}, "_method": {"PUT"}, "authenticity_token": {webtest.Token(t, edit)}}
	if w := client.Post(path, invalid, 422); w.Header().Get("Referrer-Policy") != "no-referrer" || !strings.Contains(w.Body.String(), "ada@example.org") {
		t.Fatal("missing referrer policy or verified username on invalid password")
	}
	queries()
	webtest.AssertRedirect(t, client.Post(path, values, 302), target)
	if got := queries(); len(got) != 9 {
		t.Errorf("reset used %d statements, want 9\n%s", len(got), strings.Join(got, "\n"))
	}
	room := client.Get("/rooms/1", 200)
	values.Set("authenticity_token", webtest.Token(t, room))
	values.Set("password", "second attempt")
	webtest.AssertRedirect(t, client.Post(path, values, 302), newPath)
	if count, err := accounts.Sessions.Count(ctx, records); err != nil || count != 1 {
		t.Fatalf("expected one replacement session, got %d, err=%v", count, err)
	}
	if _, err := accounts.Resume(ctx, records, token); !errors.Is(err, accounts.ErrUnauthorized) {
		t.Fatal("old session survived")
	}
	if got := client.Get(path, 302).Header().Get("Location"); got != newPath {
		t.Fatal("reused link")
	}
	if !strings.Contains(client.Get(newPath, 200).Body.String(), "expired") {
		t.Fatal("missing expiry notice")
	}
	if _, err := accounts.SignIn(ctx, records, "ada@example.org", "new passphrase", ""); err != nil {
		t.Fatal(err)
	}
}

func checkResetRejection(t *testing.T, client *webtest.Session, db *sql.DB, path string) {
	t.Helper()
	const prefix = "/session/password_resets/"
	client.Get(prefix+"invalid", 302)
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET status='deactivated'"); err != nil {
		t.Fatal(err)
	}
	client.Get(path, 302)
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET status='active'"); err != nil {
		t.Fatal(err)
	}
	csrf := client.GetToken(path)
	checkLinkFailure(t, db, client, path, prefix+"{token}", url.Values{
		"authenticity_token": {csrf}, "_method": {"PATCH"}, "password": {"attempted password"},
	}, strings.TrimPrefix(path, prefix))
}

func TestResetAccess(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	t.Setenv("RESET_KEY", "")
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/session/password_resets"
	const origin = "https://campfire.example"
	webtest.New(t, app, origin).Get(path+"/new", 404)
	secret := strings.Repeat("ac", 32)
	t.Setenv("RESET_KEY", secret)
	t.Setenv("SMTP_ENABLED", "false")
	app, err = web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	webtest.New(t, app, origin).Get(path+"/new", 404)
	t.Setenv("SMTP_ENABLED", "")
	app, err = web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, origin)
	if client.Get(path+"/new", 302).Header().Get("Location") != "/first_run" {
		t.Fatal("expected first run")
	}
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "initial secret"})
	if err != nil {
		t.Fatal(err)
	}
	links, err := accounts.NewMailLinks(secret)
	if err != nil {
		t.Fatal(err)
	}
	sent := false
	worker := accounts.AccountMailer{Origin: origin, From: "team@example.org", Deliver: func(context.Context, mailer.Message) error { sent = true; return nil }}
	poll, err := worker.Poll(records, links)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{
		"UPDATE users SET status='banned'",
		"UPDATE users SET status='deactivated'",
		"UPDATE users SET status='active',role='bot'",
	} {
		const sidebar = "/users/me/sidebar"
		browser := signedIn(t, app, token)
		browser.Get(sidebar, 200)
		if _, err := db.ExecContext(ctx, change); err != nil {
			t.Fatal(err)
		}
		if got := browser.Get(sidebar, 302).Header().Get("Location"); got != "/session/new?return_to="+url.QueryEscape(sidebar) {
			t.Fatalf("%s redirected to %q", change, got)
		}
		if _, err := accounts.Resume(ctx, records, token); !errors.Is(err, accounts.ErrUnauthorized) {
			t.Fatal("session still usable", change)
		}
		if err := accounts.RequestReset(ctx, records, "ada@example.org"); err != nil {
			t.Fatal(err)
		}
		if ok, err := poll(ctx); !ok || err != nil || sent {
			t.Fatal("expected no email for this person", ok, sent, err)
		}
		if _, err := db.ExecContext(t.Context(), "UPDATE users SET status='active',role='member'"); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_jobs_pending").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	for i, address := range []string{"ada@example.org", " ADA@example.org ", "ada@example.org", "Ada@example.org"} {
		csrf := client.GetToken(path + "/new")
		client.Post(path, url.Values{"email_address": {address}, "authenticity_token": {csrf}}, 302)
		notice := client.Get(path+"/new", 200).Body.String()
		if strings.Contains(notice, "Too many requests") != (i == 3) {
			t.Fatal(notice)
		}
	}
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_jobs_pending").Scan(&count); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	// The four requests above and password submissions share an IP limit.
	// Only requests for mail count toward the separate address limit.
	for attempt := 5; attempt <= 11; attempt++ {
		csrf := client.GetToken(path + "/new")
		form := url.Values{"authenticity_token": {csrf}, "_method": {"PATCH"}, "password": {"new password"}}
		webtest.AssertRedirect(t, client.Post(path+"/invalid", form, 302), path+"/new")
		want := "That link has expired"
		if attempt == 11 {
			want = "Too many requests"
		}
		if !strings.Contains(client.Get(path+"/new", 200).Body.String(), want) {
			t.Fatalf("attempt %d should report %q", attempt, want)
		}
	}
}
