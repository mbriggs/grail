package web_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

func init() { resourceSession = signInForTest }

func signInForTest(t *testing.T, db *sql.DB) *http.Cookie {
	t.Helper()
	ctx := t.Context()
	const email = "customer@example.org"
	hash, err := bcrypt.GenerateFromPassword([]byte("test password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = accounts.Users.Create(ctx, db, accounts.Users.EmailAddress.Set(email), accounts.Users.PasswordDigest.Set(string(hash))); err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SignIn(ctx, db, email, "test password", "")
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: "session_token", Value: token}
}

func TestSessions(t *testing.T) {
	ctx := t.Context()

	db := testdb.SQLite(t, os.DirFS("../db/migrate"))

	hash, err := bcrypt.GenerateFromPassword([]byte("secret phrase"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	address, err := accounts.NormalizeEmail(" Ada@Example.org ")
	if err != nil {
		t.Fatal(err)
	}
	user, err := accounts.Users.Create(ctx, db, accounts.Users.EmailAddress.Set(address), accounts.Users.PasswordDigest.Set(string(hash)))
	if err != nil {
		t.Fatal(err)
	}

	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "https://shop.example")
	cookie := func(w *httptest.ResponseRecorder, name string) *http.Cookie {
		t.Helper()
		for _, c := range w.Result().Cookies() {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("missing cookie %s", name)
		return nil
	}
	csrf := func() string { return webtest.Token(t, client.Get("/session/new", 200)) }
	guest := webtest.New(t, handler, "https://shop.example")
	guest.Get("/session", 302)
	form := client.Get("/session/new", 200)
	pre := webtest.Token(t, form)
	previousSecret := cookie(form, "__Host-grail_csrf")
	values := url.Values{"email_address": {" ADA@Example.org "}, "password": {"do not redisplay"}, "authenticity_token": {pre}, "return_to": {"//other.example"}}
	if strings.Contains(client.Post("/session", values, 401).Body.String(), "do not redisplay") {
		t.Fatal("password redisplayed")
	}
	values.Set("password", "secret phrase")
	request := httptest.NewRequest("POST", "/session", strings.NewReader(values.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("User-Agent", "first device")
	request.Header.Set("X-Forwarded-For", "1.1.1.1")
	login := client.Do(request, 302)
	started, err := accounts.Sessions.Sole(ctx, db)
	if err != nil || started.IPAddress != "192.0.2.1" || started.UserAgent != "first device" || started.LastActiveAt <= 0 {
		t.Fatal("missing initial device", started.IPAddress, started.UserAgent, err)
	}
	if _, err := db.Exec("UPDATE sessions SET last_active_at=0"); err != nil {
		t.Fatal(err)
	}
	next := httptest.NewRequest("GET", "/session", nil)
	next.RemoteAddr = "10.1.2.3:4321"
	next.Header.Set("User-Agent", "new device")
	client.Do(next, 200)
	updated, err := accounts.Sessions.Sole(ctx, db)
	if err != nil || updated.IPAddress != "" || updated.UserAgent != "new device" || updated.LastActiveAt <= 0 || updated.ExpiresAt != started.ExpiresAt {
		t.Fatal("bad session refresh", updated.IPAddress, updated.UserAgent, err)
	}
	if path := login.Header().Get("Location"); path != "/" {
		t.Fatal(path)
	}
	const name = "__Host-session_token"
	first := cookie(login, name)
	if !first.HttpOnly || !first.Secure || first.SameSite != http.SameSiteLaxMode || first.Path != "/" {
		t.Fatal("bad cookie")
	}
	if !strings.Contains(client.Get("/session", 200).Body.String(), "ada@example.org") {
		t.Fatal("missing account")
	}
	logout := url.Values{"_method": {"DELETE"}, "authenticity_token": {pre}}
	// Even a restored pre-login secret cannot authenticate this session.
	client.SetCookie(previousSecret)
	client.Post("/session", logout, 403)
	values.Set("authenticity_token", csrf())
	values.Set("return_to", "/session?tab=security")
	login = client.Post("/session", values, 302)
	if path := login.Header().Get("Location"); path != "/session?tab=security" {
		t.Fatal(path)
	}
	current := cookie(login, name)
	if current.Value == first.Value {
		t.Fatal("no rotation")
	}
	client.SetCookie(first)
	client.Get("/session", 302)
	client.SetCookie(current)
	// A failed remote disconnect must not restore access to this session.
	if _, err := db.Exec("CREATE TRIGGER offline BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END"); err != nil {
		t.Fatal(err)
	}
	logout.Set("authenticity_token", csrf())
	if cookie(client.Post("/session", logout, 302), name).MaxAge >= 0 {
		t.Fatal("session cookie survived sign out")
	}
	client.SetCookie(current)
	client.Get("/session", 302)
	values.Set("authenticity_token", csrf())
	client.Post("/session", values, 302)
	if _, err := accounts.Sessions.Where(accounts.Sessions.UserID.Eq(user.ID)).UpdateAll(ctx, db, accounts.Sessions.ExpiresAt.Set(0)); err != nil {
		t.Fatal(err)
	}
	client.Get("/session", 302)
	values.Set("authenticity_token", csrf())
	values.Add("password", "ambiguous")
	for range 6 {
		client.Post("/session", values, 400)
	}
	if body := client.Post("/session", values, 429).Body.String(); !strings.Contains(body, `name="return_to" value="/session?tab=security"`) {
		t.Fatal("rate limit lost the return path")
	}
}

func checkLinkFailure(t *testing.T, db *sql.DB, client *webtest.Session, path, route string, fields url.Values, secrets ...string) {
	t.Helper()
	if _, err := db.Exec("CREATE TRIGGER fail_session BEFORE INSERT ON sessions BEGIN SELECT raise(ABORT,'unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, e report.Event) { events = append(events, e) })
	req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(fields.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := client.Do(req, 500)
	if _, err := db.Exec("DROP TRIGGER fail_session"); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || !strings.Contains(events[0].Fields["route"], route) || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("link failure must report the route pattern and suppress referrers")
	}
	for _, secret := range secrets {
		if strings.Contains(fmt.Sprint(events[0].Fields), secret) || strings.Contains(w.Body.String(), secret) {
			t.Fatal("link failure exposed a bearer token")
		}
	}
}

func TestFormMetadata(t *testing.T) {
	db, _, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"http://campfire.example", "https://campfire.example"} {
		guest := webtest.New(t, app, origin)
		read := httptest.NewRequest("GET", "/session/new", nil)
		read.Header.Set("Sec-Fetch-Site", "cross-site")
		csrf := webtest.Token(t, guest.Do(read, 200))
		for _, tc := range []struct{ site, origin, token string }{
			{"same-origin", origin, ""}, {"same-site", origin, ""}, {"", origin, "old token"},
			{"cross-site", origin, csrf}, {"garbage", origin, csrf},
			{"same-site", "https://foreign.example", csrf}, {"same-site", "null", csrf},
			{"none", origin, ""},
		} {
			form := url.Values{"email_address": {"ada@example.org"}, "password": {"secret123456"}, "authenticity_token": {tc.token}}
			req := httptest.NewRequest("POST", "/session", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", tc.origin)
			if tc.site != "" {
				req.Header.Set("Sec-Fetch-Site", tc.site)
			}
			guest.Do(req, 403)
		}
		guest.Post("/session", url.Values{"email_address": {"ada@example.org"}, "password": {"secret123456"}, "authenticity_token": {csrf}}, 302)
		page := guest.Get("/rooms/1", 200)
		fields := url.Values{"authenticity_token": {webtest.Token(t, page)}, "_method": {"DELETE"}}
		req := httptest.NewRequest("POST", "/rooms/1", strings.NewReader(fields.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		guest.Do(req, 403)
		guest.Get("/rooms/1", 200)
	}
}
