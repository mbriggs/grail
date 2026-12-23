package web_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web/webtest"
	"golang.org/x/crypto/bcrypt"
)

func signInForTest(t *testing.T, db *sql.DB) string {
	records := sqlite.Wrap(db)
	t.Helper()
	ctx := t.Context()
	const email = "customer@example.org"
	hash, err := bcrypt.GenerateFromPassword([]byte("test password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = accounts.Users.Create(ctx, records, accounts.Users.EmailAddress.Set(email), accounts.Users.PasswordDigest.Set(string(hash))); err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SignIn(ctx, records, email, "test password", "")
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func responseCookie(t *testing.T, w *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("missing cookie %s", name)
	return nil
}

func TestForwardedSignIn(t *testing.T) {
	db, _, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	t.Setenv("GRAIL_TRUSTED_PROXIES", "10.0.0.0/8")
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://www.example.com:8443"
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.TLS = nil
		r.RemoteAddr = "10.20.1.1:4500"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", "198.51.100.100, 192.0.2.9, 10.1.2.3")
		app.ServeHTTP(w, r)
	})
	client := webtest.New(t, proxy, origin)
	const destination = "/rooms/1?q=tea%20time"
	guest := client.Get(destination, 302)
	login := "/session/new?return_to=" + url.QueryEscape(destination)
	webtest.AssertRedirect(t, guest, login)
	const saved = "__Host-sign_in_destination"
	const csrf = "__Host-grail_csrf"
	const session = "__Host-session_token"
	back := responseCookie(t, guest, saved)
	if !back.Secure || !back.HttpOnly || back.Path != "/" || back.Domain != "" || back.MaxAge <= 0 || back.MaxAge > 900 {
		t.Fatal("invalid destination cookie")
	}
	form := client.Get(login, 200)
	before := responseCookie(t, guest, csrf)
	if !before.Secure || !before.HttpOnly || !strings.Contains(form.Body.String(), `name="return_to" value="`+destination+`"`) {
		t.Fatal("missing protected form or destination")
	}
	signedIn := client.Post("/session", url.Values{
		"authenticity_token": {webtest.Token(t, form)}, "return_to": {destination},
		"email_address": {"ada@example.org"}, "password": {"secret123456"},
	}, 302)
	webtest.AssertRedirect(t, signedIn, destination)
	auth := responseCookie(t, signedIn, session)
	if !auth.Secure || !auth.HttpOnly || auth.Domain != "" || auth.Path != "/" ||
		responseCookie(t, signedIn, csrf).MaxAge >= 0 || responseCookie(t, signedIn, saved).MaxAge >= 0 {
		t.Fatal("sign-in did not rotate cookies")
	}
	started, err := accounts.Sessions.Order(accounts.Sessions.ID.Desc()).First(t.Context(), records)
	if err != nil || started.IPAddress != "192.0.2.9" {
		t.Fatal("wrong client address", started.IPAddress, err)
	}
	page := client.Get(destination, 200)
	if responseCookie(t, page, csrf).Value == before.Value {
		t.Fatal("reused pre-login CSRF cookie")
	}
	settings := client.Get("/account/edit", 200)
	if !strings.Contains(settings.Body.String(), origin+"/join/") {
		t.Fatal("invitation lost public scheme, host or port")
	}
	out := client.Post("/session", url.Values{"_method": {"DELETE"}, "authenticity_token": {webtest.Token(t, settings)}}, 302)
	webtest.AssertRedirect(t, out, "/")
	if responseCookie(t, out, csrf).MaxAge >= 0 || responseCookie(t, out, session).MaxAge >= 0 {
		t.Fatal("logout retained cookies")
	}
}

func TestSessions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := testapp.Database(t)
	records := sqlite.Wrap(db)

	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: " Ada@Example.org ", Password: "secret phrase"})
	if err != nil {
		t.Fatal(err)
	}
	if signOutErr := accounts.SignOut(ctx, events.Store{DB: records}, token, ""); signOutErr != nil {
		t.Fatal(signOutErr)
	}

	handler, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "https://shop.example")
	csrf := func() string { return client.GetToken("/session/new") }
	guest := client.NewSession()
	guest.Get("/users/me/profile", 302)
	form := client.Get("/session/new", 200)
	pre := webtest.Token(t, form)
	previousSecret := responseCookie(t, form, "__Host-grail_csrf")
	values := url.Values{"email_address": {" ADA@Example.org "}, "password": {"do not redisplay"}, "authenticity_token": {pre}, "return_to": {"//other.example"}}
	if strings.Contains(client.Post("/session", values, 401).Body.String(), "do not redisplay") {
		t.Fatal("password redisplayed")
	}
	values.Set("password", "secret phrase")
	request := webtest.Form(t, "POST", "/session", values)
	request.Header.Set("User-Agent", "first device")
	request.Header.Set("X-Forwarded-For", "1.1.1.1")
	login := client.Do(request, 302)
	started, err := accounts.Sessions.Sole(ctx, records)
	if err != nil || started.IPAddress != "192.0.2.1" || started.UserAgent != "first device" || started.LastActiveAt <= 0 {
		t.Fatal("missing initial device", started.IPAddress, started.UserAgent, err)
	}
	if _, execErr := db.ExecContext(t.Context(), "UPDATE sessions SET last_active_at=0"); execErr != nil {
		t.Fatal(execErr)
	}
	next := httptest.NewRequestWithContext(t.Context(), "GET", "/users/me/profile", nil)
	next.RemoteAddr = "10.1.2.3:4321"
	next.Header.Set("User-Agent", "new device")
	client.Do(next, 200)
	updated, err := accounts.Sessions.Sole(ctx, records)
	if err != nil || updated.IPAddress != "" || updated.UserAgent != "new device" || updated.LastActiveAt <= 0 || updated.ExpiresAt != started.ExpiresAt {
		t.Fatal("bad session refresh", updated.IPAddress, updated.UserAgent, err)
	}
	if path := login.Header().Get("Location"); path != "/" {
		t.Fatal(path)
	}
	const name = "__Host-session_token"
	first := responseCookie(t, login, name)
	if !first.HttpOnly || !first.Secure || first.SameSite != http.SameSiteLaxMode || first.Path != "/" {
		t.Fatal("bad cookie")
	}
	if !strings.Contains(client.Get("/users/me/profile", 200).Body.String(), "ada@example.org") {
		t.Fatal("missing account")
	}
	logout := url.Values{"_method": {"DELETE"}, "authenticity_token": {pre}}
	// Even a restored pre-login secret cannot authenticate this session.
	client.SetCookie(previousSecret)
	client.Post("/session", logout, 403)
	values.Set("authenticity_token", csrf())
	values.Set("return_to", "/users/me/profile?tab=security")
	login = client.Post("/session", values, 302)
	if path := login.Header().Get("Location"); path != "/users/me/profile?tab=security" {
		t.Fatal(path)
	}
	current := responseCookie(t, login, name)
	if current.Value == first.Value {
		t.Fatal("no rotation")
	}
	client.SetCookie(first)
	client.Get("/users/me/profile", 302)
	client.SetCookie(current)
	// A failed remote disconnect must not restore access to this session.
	if _, err := db.ExecContext(t.Context(), "CREATE TRIGGER offline BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END"); err != nil {
		t.Fatal(err)
	}
	logout.Set("authenticity_token", csrf())
	if responseCookie(t, client.Post("/session", logout, 302), name).MaxAge >= 0 {
		t.Fatal("session cookie survived sign out")
	}
	client.SetCookie(current)
	client.Get("/users/me/profile", 302)
	values.Set("authenticity_token", csrf())
	client.Post("/session", values, 302)
	if _, err := accounts.Sessions.Where(accounts.Sessions.UserID.Eq(started.UserID)).UpdateAll(ctx, records, accounts.Sessions.ExpiresAt.Set(0)); err != nil {
		t.Fatal(err)
	}
	client.Get("/users/me/profile", 302)
	values.Set("authenticity_token", csrf())
	values.Add("password", "ambiguous")
	for range 6 {
		client.Post("/session", values, 400)
	}
	if body := client.Post("/session", values, 429).Body.String(); !strings.Contains(body, `name="return_to" value="/users/me/profile?tab=security"`) {
		t.Fatal("rate limit lost the return path")
	}
	values.Set("email_address", "a&b@example.org")
	values.Set("password", "never redisplay")
	body := client.Post("/session", values, 429).Body.String()
	if !strings.Contains(body, `value="a&amp;b@example.org"`) || strings.Contains(body, "never redisplay") || !strings.Contains(body, "Try again later.") {
		t.Fatal("rate limit should retain the escaped email and retry hint only")
	}
	values.Add("email_address", "other@example.org")
	if body := client.Post("/session", values, 429).Body.String(); strings.Contains(body, "@example.org") {
		t.Fatal("ambiguous email redisplayed")
	}
}

func checkLinkFailure(t *testing.T, db *sql.DB, client *webtest.Session, path, route string, fields url.Values, secrets ...string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), "CREATE TRIGGER fail_session BEFORE INSERT ON sessions BEGIN SELECT raise(ABORT,'unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, e report.Event) { events = append(events, e) })
	req := webtest.Form(t, "POST", path, fields).WithContext(ctx)
	w := client.Do(req, 500)
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER fail_session"); err != nil {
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
	t.Parallel()
	db, _, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"http://campfire.example", "https://campfire.example"} {
		guest := webtest.New(t, app, origin)
		read := httptest.NewRequestWithContext(t.Context(), "GET", "/session/new", nil)
		read.Header.Set("Sec-Fetch-Site", "cross-site")
		csrf := webtest.Token(t, guest.Do(read, 200))
		for _, tc := range []struct{ site, origin, token string }{
			{"same-origin", origin, ""}, {"same-site", origin, ""}, {"", origin, "old token"},
			{"cross-site", origin, csrf}, {"garbage", origin, csrf},
			{"same-site", "https://foreign.example", csrf}, {"same-site", "null", csrf},
			{"none", origin, ""},
		} {
			form := url.Values{"email_address": {"ada@example.org"}, "password": {"secret123456"}, "authenticity_token": {tc.token}}
			req := webtest.Form(t, "POST", "/session", form)
			req.Header.Set("Origin", tc.origin)
			if tc.site != "" {
				req.Header.Set("Sec-Fetch-Site", tc.site)
			}
			guest.Do(req, 403)
		}
		guest.Post("/session", url.Values{"email_address": {"ada@example.org"}, "password": {"secret123456"}, "authenticity_token": {csrf}}, 302)
		page := guest.Get("/rooms/1", 200)
		fields := url.Values{"authenticity_token": {webtest.Token(t, page)}, "_method": {"DELETE"}}
		req := webtest.Form(t, "POST", "/rooms/1", fields)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		guest.Do(req, 403)
		guest.Get("/rooms/1", 200)
	}
}
