package web_test

import (
	"bytes"
	"context"
	"errors"
	"html"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestProfilePushTools(t *testing.T) {
	db, token, _ := twoReaders(t)
	t.Setenv("SECRET_KEY_BASE", strings.Repeat("a", 64))
	t.Setenv("GRAIL_ALLOWED_HOSTS", "campfire.example")
	t.Setenv("GRAIL_TRUSTED_PROXIES", "10.0.0.0/8")
	const path = "/users/me/push_subscriptions"
	for _, env := range []string{"", "development", "test", "production", "staging"} {
		t.Setenv("GRAIL_ENV", env)
		app, err := web.Routes(sqlite.Wrap(db))
		if err != nil {
			t.Fatal(err)
		}
		client := webtest.New(t, app, "https://campfire.example")
		client.SetSession(controllers.SessionCookie, token)
		body := client.Get("/users/me/profile", 200).Body.String()
		want := env == "" || env == "development"
		if linked := strings.Contains(body, `href="`+path+`"`); linked != want {
			t.Errorf("GRAIL_ENV=%q linked device tools = %t, want %t", env, linked, want)
		}
		client.Get(path, 200)
	}
}

func TestBrowserProfilePassword(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, ada, _ := twoReaders(t)
	second, err := accounts.SignIn(t.Context(), sqlite.Wrap(db), "ada@example.org", "secret123456", "")
	if err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "profile-password", ada, second)
}

func TestBrowserProfileEmail(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, ada, _ := twoReaders(t)
	runRoomBrowser(t, db, "profile-email", ada)
}

func TestProfileBackPath(t *testing.T) {
	t.Parallel()
	db, _, member := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "https://campfire.example")
	client.SetSession(controllers.SessionCookie, member)
	for _, tc := range []struct{ from, want string }{
		{"https://campfire.example/users/2", "/users/2"},
		{"https://campfire.example/account/users?page=2", "/account/users?page=2"},
		{"https://campfire.example/users/me/profile?self=1", "/"},
		{"https://campfire.example.other/rooms/2", "/"},
		{"http://campfire.example/rooms/2", "/"},
		{"https://campfire.example//other", "/"},
		{"", "/"},
	} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/users/me/profile", nil)
		req.Header.Set("Referer", tc.from)
		body := client.Do(req, 200).Body.String()
		if !strings.Contains(controllertest.Unversioned(body), `<a href="`+tc.want+`" class="btn btn--icon"><img src="/assets/arrow-left.svg" alt="Back"`) {
			t.Errorf("profile from %q should return to %q", tc.from, tc.want)
		}
	}
}

var portrait = regexp.MustCompile(`<img src="([^"]+)"[^>]* id="preview"`)

func profileAvatar(t *testing.T, client *webtest.Session) string {
	t.Helper()
	page := client.Get("/users/me/profile", 200).Body.String()
	image := portrait.FindStringSubmatch(page)
	if image == nil {
		t.Fatal("missing profile portrait")
	}
	src := image[1]
	if !strings.HasPrefix(src, "/users/") || !strings.Contains(src, "/avatar?v=") {
		t.Fatal("missing versioned profile portrait")
	}
	return html.UnescapeString(src)
}

func expectInitials(t *testing.T, client *webtest.Session, path string) {
	t.Helper()
	if !strings.Contains(client.Get(path, 200).Body.String(), ">A</text>") {
		t.Fatal("expected initials after removing or rejecting the avatar")
	}
}

func TestProfileCredentials(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	var avatar bytes.Buffer
	if encodeErr := png.Encode(&avatar, image.NewRGBA(image.Rect(0, 0, 2, 2))); encodeErr != nil {
		t.Fatal(encodeErr)
	}
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "correct horse", Avatar: avatar.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	other, err := accounts.SignIn(ctx, records, "ada@example.org", "correct horse", "")
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	conn := socketFor(t, app, token)
	const path = "/users/me/profile"
	photo := profileAvatar(t, client)
	client.NewSession().Get(photo, 302)
	client.Get("/users/me/avatar", 404)
	response := client.Get(photo, 200)
	if response.Header().Get("Content-Type") != "image/png" || !bytes.Equal(response.Body.Bytes(), avatar.Bytes()) {
		t.Fatal("wrong avatar")
	}
	client.Post("/users/me/avatar", url.Values{"_method": {"DELETE"}, "authenticity_token": {client.GetToken(path)}}, 302)
	expectInitials(t, client, photo)
	update := func(fields url.Values, status int) string {
		t.Helper()
		fields.Set("authenticity_token", client.GetToken(path))
		fields.Set("_method", "PATCH")
		return html.UnescapeString(client.Post(path, fields, status).Body.String())
	}
	update(url.Values{"user[role]": {"bot"}}, 400)
	update(url.Values{"user[bio]": {"Hello <world>"}, "user[role]": {"bot"}}, 302)
	page := client.Get(path, 200).Body.String()
	if !strings.Contains(page, "Hello &lt;world&gt;") || !strings.Contains(page, "✓") || strings.Contains(client.Get(path, 200).Body.String(), "✓") {
		t.Fatal("expected saved bio and one save notice")
	}
	upload := func(values url.Values, status int) {
		t.Helper()
		values.Set("authenticity_token", client.GetToken(path))
		values.Set("_method", "PATCH")
		client.Do(webtest.Multipart(t, path, values, webtest.File{Field: "user[avatar]", Name: "avatar.png", Data: avatar.Bytes()}), status)
	}
	upload(url.Values{"user[bio]": {"one", "two"}}, 400)
	expectInitials(t, client, photo)
	upload(url.Values{}, 302)
	client.Get(photo, 200)
	if strings.Contains(client.Get("/account/edit", 200).Body.String(), "It may take up to 30 minutes") {
		t.Fatal("account settings consumed the profile notice")
	}
	client.Do(httptest.NewRequestWithContext(t.Context(), http.MethodHead, path, nil), 200)
	page = client.Get(path, 200).Body.String()
	if !strings.Contains(page, "Hello &lt;world&gt;") || !strings.Contains(page, "It may take up to 30 minutes") || strings.Contains(client.Get(path, 200).Body.String(), "It may take up to 30 minutes") {
		t.Fatal("expected unchanged bio and one avatar notice")
	}
	rejected := update(url.Values{"user[email_address]": {"wrong@example.org"}, "user[name]": {"Bad"}, "user[bio]": {"Long draft"}}, 422)
	for _, want := range []string{"Enter your current password to change", "Your saved email address is ada@example.org.", `value="wrong@example.org"`, `value="Bad"`, "Long draft</textarea>"} {
		if !strings.Contains(rejected, want) {
			t.Errorf("the rejected form lacks %q", want)
		}
	}
	rejected = update(url.Values{"user[name]": {"Bad"}, "user[password]": {"wrong-secret"}, "user[password_challenge]": {"wrong-secret"}}, 422)
	if !strings.Contains(rejected, "That isn't your current password.") || strings.Contains(rejected, "wrong-secret") {
		t.Fatal("missing incorrect password alert, or a password in the page")
	}
	u, err := accounts.Users.Find(ctx, records, 1)
	if err != nil || u.Name != "Ada" || u.Email() != "ada@example.org" || u.Role != "administrator" {
		t.Fatal("unauthorized change", err)
	}
	if _, resumeErr := accounts.Resume(ctx, records, other); resumeErr != nil {
		t.Fatal(resumeErr)
	}
	change := url.Values{"user[password]": {"second password"}, "user[password_challenge]": {"correct horse"}, "user[email_address]": {"NEW@example.org"}}
	if _, execErr := db.ExecContext(t.Context(), "CREATE TRIGGER fail_session BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'failure'); END"); execErr != nil {
		t.Fatal(execErr)
	}
	update(change, 500)
	previous := profileAvatar(t, client)
	upload(change, 500)
	if profileAvatar(t, client) != previous {
		t.Fatal("failed session creation committed the replacement avatar")
	}
	if _, resumeErr := accounts.Resume(ctx, records, other); resumeErr != nil {
		t.Fatal(resumeErr)
	}
	if _, execErr := db.ExecContext(t.Context(), "DROP TRIGGER fail_session"); execErr != nil {
		t.Fatal(execErr)
	}
	client.Post("/users/me/avatar", url.Values{"_method": {"DELETE"}, "authenticity_token": {client.GetToken(path)}}, 302)
	expectInitials(t, client, photo)
	// Two tabs share cookies, but the open form keeps its original CSRF token.
	stale := client.GetToken(path)
	upload(change, 302)
	if media := client.Get(photo, 200).Header().Get("Content-Type"); media != "image/webp" {
		t.Fatal("uploaded avatar", media)
	}
	if !strings.Contains(client.Get(path, 200).Body.String(), "new@example.org") {
		t.Fatal("missing updated address")
	}
	client.Post(path, url.Values{"_method": {"PATCH"}, "authenticity_token": {stale}, "user[name]": {"Stale edit"}}, 403)
	if user, findErr := accounts.Users.Find(ctx, records, 1); findErr != nil || user.Name != "Ada" {
		t.Fatal("old form changed the profile", findErr)
	}
	for _, old := range []string{token, other} {
		if _, resumeErr := accounts.Resume(ctx, records, old); !errors.Is(resumeErr, accounts.ErrUnauthorized) {
			t.Fatal("old session survived", resumeErr)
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
	update(url.Values{"user[email_address]": {""}}, 422)
	if u, err := accounts.Users.Find(ctx, records, 1); err != nil || u.Email() != "new@example.org" {
		t.Fatal("address cleared without a password", err)
	}
	update(url.Values{"user[email_address]": {""}, "user[password_challenge]": {"second password"}}, 302)
	if u, err := accounts.Users.Find(ctx, records, 1); err != nil || u.EmailAddress != nil {
		t.Fatal("blank address should persist as NULL", err)
	}
	update(url.Values{"user[email_address]": {"ada@example.org"}, "user[password_challenge]": {"second password"}}, 302)
	if u, err := accounts.Users.Find(ctx, records, 1); err != nil || u.Email() != "ada@example.org" {
		t.Fatal("could not restore address", err)
	}
	update(url.Values{"user[password]": {"third password"}, "user[password_challenge]": {"second password"}}, 302)
	client.Get(path, 200)
	if _, err := accounts.SignIn(ctx, records, "ada@example.org", "third password", ""); err != nil {
		t.Fatal("password-only rotation", err)
	}
}

func TestProfileEmailConflict(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/users/me/profile"
	form := url.Values{
		"_method": {"PATCH"}, "authenticity_token": {client.GetToken(path)},
		"user[name]": {"Changed"}, "user[email_address]": {" PAT@example.org "},
		"user[password]": {"new secret"}, "user[password_challenge]": {"secret123456"},
	}
	if body := client.Post(path, form, 409).Body.String(); !strings.Contains(body, "That email address is already in use.") || !strings.Contains(body, `value="Changed"`) {
		t.Fatal("missing address conflict notice")
	}
	// A different constraint failure must reach the error handler even if
	// it comes from the same index as a duplicate submitted address.
	if _, execErr := db.ExecContext(t.Context(), `CREATE TRIGGER conflict AFTER UPDATE OF name ON users
 BEGIN UPDATE users SET email_address='pat@example.org' WHERE id=NEW.id; END`); execErr != nil {
		t.Fatal(execErr)
	}
	form.Set("user[email_address]", " ADA@example.org ")
	form.Del("user[password]")
	form.Del("user[password_challenge]")
	client.Post(path, form, 500)
	user, err := accounts.Users.Find(t.Context(), records, 1)
	if err != nil || user.Name != "Ada" || user.Email() != "ada@example.org" {
		t.Fatal("partial edit survived conflict", err)
	}
	if _, err := accounts.Resume(t.Context(), records, token); err != nil {
		t.Fatal("conflict replaced the original session", err)
	}
}

func TestProfileChallengeLimit(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/users/me/profile"
	fields := func() url.Values {
		return url.Values{"_method": {"PATCH"}, "authenticity_token": {client.GetToken(path)}}
	}
	submit := func(name, password, challenge string, status int, want string) {
		t.Helper()
		data := fields()
		data.Set("user[name]", name)
		data.Set("user[email_address]", "ada@example.org")
		data.Set("user[password]", password)
		data.Set("user[password_challenge]", challenge)
		page := client.Post(path, data, status)
		if status == 302 {
			page = client.Get(path, 200)
		}
		if !strings.Contains(page.Body.String(), want) || !strings.Contains(page.Body.String(), `value="`+name+`"`) {
			t.Fatalf("missing %q after submitting %q", want, name)
		}
	}
	submit("Ada", "", "", 302, "✓")
	for range 10 {
		submit("Ada", "", " ", 302, "✓")
	}
	const blocked = "Too many attempts. Try again in a few minutes."
	submit("Blocked", "new password", " ", 429, blocked)
	submit("Blocked", "new password", "secret123456", 429, blocked)
	submit("Blocked", "new password", "", 422, "Enter your current password")
	if u, err := accounts.Users.Find(t.Context(), records, 1); err != nil || u.Name != "Ada" {
		t.Fatal("refused edit changed the user", err)
	}
	submit("Allowed", "", "", 302, "✓")
	if u, err := accounts.Users.Find(t.Context(), records, 1); err != nil || u.Name != "Allowed" {
		t.Fatal("ordinary edit throttled", err)
	}
	rejectOversizedAvatar(t, client, path, fields())
	expectInitials(t, client, profileAvatar(t, client))
	foreign := fields()
	foreign.Set("user[name]", "Blocked")
	client.Post("/users/2/profile", foreign, 404)
	if u, err := accounts.Users.Find(t.Context(), records, 2); err != nil || u.Name != "<em>Kevin</em>" {
		t.Fatal("edited another user", err)
	}
}

func TestProfileParameterShapes(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/users/me/profile"
	csrf := client.GetToken(path)
	for _, key := range []string{"user[password(1)]", "user[password][]", "user[password_challenge][nested]", "user[avatar][]"} {
		form := url.Values{"authenticity_token": {csrf}, "_method": {"PATCH"}, "user[name]": {"Changed"}, key: {"new secret"}}
		client.Post(path, form, 400)
		client.Do(webtest.Multipart(t, path, form), 400)
	}
	form := url.Values{"authenticity_token": {csrf}, "_method": {"PATCH"}, "user[name]": {"Changed"}}
	client.Do(webtest.Multipart(t, path, form, webtest.File{Field: "user[avatar][]", Name: "avatar.png"}), 400)
	for _, value := range []string{"false", "[]", "{}", "0"} {
		body := `{"user":{"name":"Changed","password":"new secret","password_challenge":` + value + `}}`
		r := httptest.NewRequestWithContext(t.Context(), "PATCH", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		client.Do(r, 400)
	}
	if u, err := accounts.Users.Find(t.Context(), records, 1); err != nil || u.Name != "Ada" {
		t.Fatal("partial edit survived a malformed credential", err)
	}
	if _, err := accounts.Resume(t.Context(), records, token); err != nil {
		t.Fatal(err)
	}
}
