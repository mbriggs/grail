package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"golang.org/x/image/webp"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestFirstRun(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	h, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	s := webtest.New(t, h, "https://campfire.example")
	webtest.AssertRedirect(t, s.Get("/", 302), "/session/new")
	webtest.AssertRedirect(t, s.Get("/session/new", 302), "/first_run")
	fields := url.Values{"user[name]": {"Ada"}, "user[email_address]": {"ADA@example.org"}, "user[password]": {"secret123456"}, "account[name]": {"Other"}, "user[role]": {"bot"}}
	fields.Set("authenticity_token", s.GetToken("/first_run"))
	rejectOversizedAvatar(t, s, "/first_run", fields)
	req := webtest.Multipart(t, "/first_run", fields, webtest.File{Field: "user[avatar]", Name: "bad.png", Data: []byte("not a picture")})
	webtest.AssertRedirect(t, s.Do(req, 302), "/first_run")
	page := s.Get("/first_run", 200)
	if !strings.Contains(page.Body.String(), "Avatar is too large") {
		t.Fatal(page.Body.String())
	}
	if strings.Contains(s.Get("/first_run", 200).Body.String(), "Avatar is too large") {
		t.Fatal("flash persisted after display")
	}
	fields.Set("authenticity_token", webtest.Token(t, page))
	webtest.AssertRedirect(t, s.Post("/first_run", fields, 302), "/")
	webtest.AssertRedirect(t, s.Get("/first_run", 302), "/")
	webtest.AssertRedirect(t, s.Get("/", 302), "/rooms/1")
	room := s.Get("/rooms/1", 200)
	if got := room.Body.String(); !strings.Contains(got, "All Talk") {
		t.Fatal(got)
	}
	var count int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM accounts,users u JOIN rooms r ON r.creator_id=u.id
 JOIN memberships m ON m.room_id=r.id AND m.user_id=u.id JOIN sessions s ON s.user_id=u.id
 WHERE accounts.name='Campfire' AND u.role='administrator' AND u.name='Ada' AND u.email_address='ada@example.org'
 AND r.type='Rooms::Open' AND r.name='All Talk' AND m.involvement='mentions'`).Scan(&count)
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
	checkFirstMessage(t, s, webtest.Token(t, room))
}

// Exercise the same session transitions as grail_setup_trace_test.rb.
func checkFirstMessage(t *testing.T, s *webtest.Session, token string) {
	t.Helper()
	const body = "<strong>Hello</strong>"
	const stream = "text/vnd.turbo-stream.html"
	post := webtest.Form(t, "POST", "/rooms/1/messages", url.Values{
		"authenticity_token": {token}, "message[body]": {body}, "message[client_message_id]": {"123"},
	})
	post.Header.Set("Accept", stream)
	reply := s.Do(post, 200)
	if media, _, _ := strings.Cut(reply.Header().Get("Content-Type"), ";"); media != stream {
		t.Fatal(media)
	}
	logout := url.Values{"_method": {"DELETE"}, "authenticity_token": {token}}
	webtest.AssertRedirect(t, s.Post("/session", logout, 302), "/")
	login := url.Values{"email_address": {"ada@example.org"}, "password": {"wrong"},
		"authenticity_token": {s.GetToken("/session/new")}}
	s.Post("/session", login, 401)
	login.Add("email_address", "other@example.org")
	s.Post("/session", login, 400)
	login.Set("email_address", "a&b@example.org")
	login.Set("password", "never redisplay")
	failed := s.Post("/session", login, 401).Body.String()
	if !strings.Contains(failed, `value="a&amp;b@example.org"`) || strings.Contains(failed, "never redisplay") {
		t.Fatal("failed sign-in should redisplay only the escaped email")
	}
	login.Set("email_address", "ada@example.org")
	login.Set("password", "secret123456")
	webtest.AssertRedirect(t, s.Post("/session", login, 302), "/")
	webtest.AssertRedirect(t, s.Get("/", 302), "/rooms/1")
	if strings.Count(s.Get("/rooms/1", 200).Body.String(), body) != 1 {
		t.Fatal("expected the first message exactly once after signing back in")
	}
}

func rejectOversizedAvatar(t *testing.T, client *webtest.Session, path string, fields url.Values) {
	t.Helper()
	data, err := os.ReadFile("testdata/oversized.png")
	if err != nil {
		t.Fatal(err)
	}
	req := webtest.Multipart(t, path, fields, webtest.File{Field: "user[avatar]", Name: "oversized.png", Data: data})
	webtest.AssertRedirect(t, client.Do(req, 302), path)
	if !strings.Contains(client.Get(path, 200).Body.String(), "Avatar is too large or can&#39;t be read") {
		t.Fatal("missing oversized avatar alert")
	}
}

func TestRegistrationFields(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "https://campfire.example")
	for _, key := range []string{"user[name]", "user[email_address]", "user[password]"} {
		fields := url.Values{"user[name]": {"Ada"}, "user[email_address]": {"ada@example.org"}, "user[password]": {"secret123456"}}
		fields.Set("authenticity_token", client.GetToken("/first_run"))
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

func TestFirstRunRetry(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	s := webtest.New(t, app, "https://campfire.example")
	fields := url.Values{"user[name]": {"Ada"}, "user[email_address]": {"ada@example.org"}, "user[password]": {"secret123456"},
		"authenticity_token": {s.GetToken("/first_run")}}
	picture, err := os.ReadFile("assets/app-icon-192.png")
	if err != nil {
		t.Fatal(err)
	}
	submit := func(status int) *httptest.ResponseRecorder {
		t.Helper()
		file := webtest.File{Field: "user[avatar]", Name: "avatar.png", Data: picture}
		return s.Do(webtest.Multipart(t, "/first_run", fields, file), status)
	}
	if _, execErr := db.ExecContext(t.Context(), "CREATE TRIGGER fail_setup BEFORE INSERT ON memberships BEGIN SELECT RAISE(ABORT,'grant failed'); END"); execErr != nil {
		t.Fatal(execErr)
	}
	if setupSession(t, submit(500)) {
		t.Fatal("failed setup sent a session cookie")
	}
	if _, execErr := db.ExecContext(t.Context(), "DROP TRIGGER fail_setup"); execErr != nil {
		t.Fatal(execErr)
	}
	webtest.AssertRedirect(t, submit(302), "/")
	avatar, err := webp.DecodeConfig(s.Get(profileAvatar(t, s), 200).Body)
	if err != nil || avatar.Width != 192 || avatar.Height != 192 {
		t.Fatal(avatar, err)
	}
}

// All visitors open setup before any of them submits it. Only the winner
// gets a cookie, even when other submissions hit preventRepeats.
func TestFirstRunVisitors(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(5)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	var winners [5]bool
	t.Run("visitors", func(t *testing.T) {
		for i := range winners {
			name := string(rune('A' + i))
			t.Run(name, func(t *testing.T) {
				client := webtest.New(t, app, "https://campfire.example")
				token := client.GetToken("/first_run")
				t.Parallel()
				fields := url.Values{"authenticity_token": {token}, "user[name]": {name},
					"user[email_address]": {name + "@example.org"}, "user[password]": {"secret123456"}}
				reply := client.Post("/first_run", fields, 302)
				webtest.AssertRedirect(t, reply, "/")
				winners[i] = setupSession(t, reply)
				target := "/session/new"
				if winners[i] {
					target = "/rooms/1"
				}
				webtest.AssertRedirect(t, client.Get("/", 302), target)
			})
		}
	})
	late := webtest.New(t, app, "https://campfire.example")
	webtest.AssertRedirect(t, late.Get("/first_run", 302), "/")
	token := late.GetToken("/session/new")
	repeated := late.Post("/first_run", url.Values{"authenticity_token": {token}}, 302)
	webtest.AssertRedirect(t, repeated, "/")
	if setupSession(t, repeated) {
		t.Fatal("repeat setup sent a session cookie")
	}
	webtest.AssertRedirect(t, late.Get("/", 302), "/session/new")
	admin, err := accounts.Users.Sole(t.Context(), records)
	if err != nil || admin.Role != "administrator" {
		t.Fatal("expected one administrator", err)
	}
	for i, won := range winners {
		if won != (admin.Name == string(rune('A'+i))) {
			t.Fatalf("visitor %d got session=%v for administrator %s", i, won, admin.Name)
		}
	}
}

func setupSession(t *testing.T, reply *httptest.ResponseRecorder) bool {
	t.Helper()
	found := false
	for _, c := range reply.Result().Cookies() {
		if c.Name == "__Host-session_token" {
			if found || c.Value == "" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
				t.Fatal("invalid administrator cookie")
			}
			found = true
		}
	}
	return found
}
