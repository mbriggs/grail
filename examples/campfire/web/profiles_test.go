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
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/webp"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestProfilePushTools(t *testing.T) {
	db, token, _ := twoReaders(t)
	t.Setenv("SECRET_KEY_BASE", strings.Repeat("a", 64))
	const path = "/users/me/push_subscriptions"
	for _, env := range []string{"", "development", "test", "production", "staging"} {
		t.Setenv("GRAIL_ENV", env)
		app, err := web.Routes(db)
		if err != nil {
			t.Fatal(err)
		}
		client := signedIn(t, app, token)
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
	second, err := accounts.SignIn(t.Context(), db, "ada@example.org", "secret123456", "")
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
	db, _, member := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "https://campfire.example")
	client.SetCookie(&http.Cookie{Name: "__Host-session_token", Value: member})
	for _, tc := range []struct{ from, want string }{
		{"https://campfire.example/users/2", "/users/2"},
		{"https://campfire.example/account/users?page=2", "/account/users?page=2"},
		{"https://campfire.example/users/me/profile?self=1", "/"},
		{"https://campfire.example.other/rooms/2", "/"},
		{"http://campfire.example/rooms/2", "/"},
		{"https://campfire.example//other", "/"},
		{"", "/"},
	} {
		req := httptest.NewRequest("GET", "/users/me/profile", nil)
		req.Header.Set("Referer", tc.from)
		body := client.Do(req, 200).Body.String()
		if !strings.Contains(body, `href="`+tc.want+`"><img src="/assets/arrow-left.svg" alt="Back"`) {
			t.Errorf("profile from %q should return to %q", tc.from, tc.want)
		}
	}
}

func profileAvatar(t *testing.T, client *webtest.Session) string {
	t.Helper()
	page := client.Get("/users/me/profile", 200).Body.String()
	_, rest, ok := strings.Cut(page, `id="preview" src="`)
	src, _, end := strings.Cut(rest, `"`)
	if !ok || !end || !strings.HasPrefix(src, "/users/") || !strings.Contains(src, "/avatar?v=") {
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
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	var avatar bytes.Buffer
	if err := png.Encode(&avatar, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "correct horse", Avatar: avatar.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	other, err := accounts.SignIn(ctx, db, "ada@example.org", "correct horse", "")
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
	photo := profileAvatar(t, client)
	webtest.New(t, app, "http://campfire.example").Get(photo, 302)
	client.Get("/users/me/avatar", 404)
	response := client.Get(photo, 200)
	if response.Header().Get("Content-Type") != "image/png" || !bytes.Equal(response.Body.Bytes(), avatar.Bytes()) {
		t.Fatal("wrong avatar")
	}
	client.Post("/users/me/avatar", url.Values{"_method": {"DELETE"}, "authenticity_token": {client.GetToken(path)}}, 302)
	expectInitials(t, client, photo)
	update := func(fields url.Values, status int) {
		t.Helper()
		fields.Set("authenticity_token", client.GetToken(path))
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
	client.Do(httptest.NewRequest(http.MethodHead, path, nil), 200)
	page = client.Get(path, 200).Body.String()
	if !strings.Contains(page, "Hello &lt;world&gt;") || !strings.Contains(page, "It may take up to 30 minutes") || strings.Contains(client.Get(path, 200).Body.String(), "It may take up to 30 minutes") {
		t.Fatal("expected unchanged bio and one avatar notice")
	}
	update(url.Values{"user[email_address]": {"wrong@example.org"}, "user[name]": {"Bad"}}, 302)
	if !strings.Contains(client.Get(path, 200).Body.String(), "Enter your current password") {
		t.Fatal("missing password challenge")
	}
	update(url.Values{"user[name]": {"Bad"}, "user[password]": {"wrong"}, "user[password_challenge]": {"wrong"}}, 302)
	if !strings.Contains(html.UnescapeString(client.Get(path, 200).Body.String()), "That isn't your current password.") {
		t.Fatal("missing incorrect password alert")
	}
	u, err := accounts.Users.Find(ctx, db, 1)
	if err != nil || u.Name != "Ada" || u.Email() != "ada@example.org" || u.Role != "administrator" {
		t.Fatal("unauthorized change", err)
	}
	if _, err := accounts.Resume(ctx, db, other); err != nil {
		t.Fatal(err)
	}
	change := url.Values{"user[password]": {"second password"}, "user[password_challenge]": {"correct horse"}, "user[email_address]": {"NEW@example.org"}}
	if _, err := db.Exec("CREATE TRIGGER fail_session BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'failure'); END"); err != nil {
		t.Fatal(err)
	}
	update(change, 500)
	previous := profileAvatar(t, client)
	upload(change, 500)
	if profileAvatar(t, client) != previous {
		t.Fatal("failed session creation committed the replacement avatar")
	}
	if _, err := accounts.Resume(ctx, db, other); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TRIGGER fail_session"); err != nil {
		t.Fatal(err)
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
	if user, err := accounts.Users.Find(ctx, db, 1); err != nil || user.Name != "Ada" {
		t.Fatal("old form changed the profile", err)
	}
	for _, old := range []string{token, other} {
		if _, err := accounts.Resume(ctx, db, old); !errors.Is(err, accounts.ErrUnauthorized) {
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
	if u, err := accounts.Users.Find(ctx, db, 1); err != nil || u.Email() != "new@example.org" {
		t.Fatal("address cleared without a password", err)
	}
	update(url.Values{"user[email_address]": {""}, "user[password_challenge]": {"second password"}}, 302)
	if u, err := accounts.Users.Find(ctx, db, 1); err != nil || u.EmailAddress != nil {
		t.Fatal("blank address should persist as NULL", err)
	}
	update(url.Values{"user[email_address]": {"ada@example.org"}, "user[password_challenge]": {"second password"}}, 302)
	if u, err := accounts.Users.Find(ctx, db, 1); err != nil || u.Email() != "ada@example.org" {
		t.Fatal("could not restore address", err)
	}
	update(url.Values{"user[password]": {"third password"}, "user[password_challenge]": {"second password"}}, 302)
	client.Get(path, 200)
	if _, err := accounts.SignIn(ctx, db, "ada@example.org", "third password", ""); err != nil {
		t.Fatal("password-only rotation", err)
	}
}

func TestProfileEmailConflict(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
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
	webtest.AssertRedirect(t, client.Post(path, form, 302), path)
	if !strings.Contains(client.Get(path, 200).Body.String(), "That email address is already in use.") {
		t.Fatal("missing address conflict notice")
	}
	// A different constraint failure must reach the error handler even if
	// it comes from the same index as a duplicate submitted address.
	if _, err := db.Exec(`CREATE TRIGGER conflict AFTER UPDATE OF name ON users
 BEGIN UPDATE users SET email_address='pat@example.org' WHERE id=NEW.id; END`); err != nil {
		t.Fatal(err)
	}
	form.Set("user[email_address]", " ADA@example.org ")
	form.Del("user[password]")
	form.Del("user[password_challenge]")
	client.Post(path, form, 500)
	user, err := accounts.Users.Find(t.Context(), db, 1)
	if err != nil || user.Name != "Ada" || user.Email() != "ada@example.org" {
		t.Fatal("partial edit survived conflict", err)
	}
	if _, err := accounts.Resume(t.Context(), db, token); err != nil {
		t.Fatal("conflict replaced the original session", err)
	}
}

func TestProfileChallengeLimit(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/users/me/profile"
	fields := func() url.Values {
		return url.Values{"_method": {"PATCH"}, "authenticity_token": {client.GetToken(path)}}
	}
	submit := func(name, password, challenge, want string) {
		t.Helper()
		data := fields()
		data.Set("user[name]", name)
		data.Set("user[email_address]", "ada@example.org")
		data.Set("user[password]", password)
		data.Set("user[password_challenge]", challenge)
		client.Post(path, data, 302)
		if !strings.Contains(client.Get(path, 200).Body.String(), want) {
			t.Fatalf("missing %q after submitting %q", want, name)
		}
	}
	submit("Ada", "", "", "✓")
	for range 10 {
		submit("Ada", "", " ", "✓")
	}
	const blocked = "Too many attempts. Try again in a few minutes."
	submit("Blocked", "new password", " ", blocked)
	submit("Blocked", "new password", "secret123456", blocked)
	submit("Blocked", "new password", "", "Enter your current password")
	if u, err := accounts.Users.Find(t.Context(), db, 1); err != nil || u.Name != "Ada" {
		t.Fatal("refused edit changed the user", err)
	}
	submit("Allowed", "", "", "✓")
	if u, err := accounts.Users.Find(t.Context(), db, 1); err != nil || u.Name != "Allowed" {
		t.Fatal("ordinary edit throttled", err)
	}
	rejectOversizedAvatar(t, client, path, fields())
	expectInitials(t, client, profileAvatar(t, client))
	foreign := fields()
	foreign.Set("user[name]", "Blocked")
	client.Post("/users/2/profile", foreign, 404)
	if u, err := accounts.Users.Find(t.Context(), db, 2); err != nil || u.Name != "<em>Kevin</em>" {
		t.Fatal("edited another user", err)
	}
}

func TestProfileParameterShapes(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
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
		r := httptest.NewRequest("PATCH", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		client.Do(r, 400)
	}
	if u, err := accounts.Users.Find(t.Context(), db, 1); err != nil || u.Name != "Ada" {
		t.Fatal("partial edit survived a malformed credential", err)
	}
	if _, err := accounts.Resume(t.Context(), db, token); err != nil {
		t.Fatal(err)
	}
}

func TestAvatarVariants(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/users/me/profile"
	photo := profileAvatar(t, client)
	expectInitials(t, client, photo)
	fields := func() url.Values {
		return url.Values{"_method": {"PATCH"}, "authenticity_token": {client.GetToken(path)}}
	}
	upload := func(data []byte) {
		t.Helper()
		values := fields()
		values.Set("user[avatar_width]", "1")
		values.Set("user[avatar_height]", "1")
		client.Do(webtest.Multipart(t, path, values, webtest.File{Field: "user[avatar]", Name: "avatar.png", Data: data}), 302)
	}
	oversized, err := os.ReadFile("testdata/oversized.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]byte{bitmap(t), oversized} {
		upload(invalid)
		expectInitials(t, client, photo)
		if n, err := accounts.Avatars.Count(t.Context(), db); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
	var source bytes.Buffer
	if err := png.Encode(&source, image.NewGray(image.Rect(0, 0, 1024, 512))); err != nil {
		t.Fatal(err)
	}
	upload(source.Bytes())
	current := profileAvatar(t, client)
	if current == photo {
		t.Fatal("upload did not change the portrait URL")
	}
	saved := client.Get(current, 200).Body.Bytes()
	upload([]byte("incomplete"))
	if profileAvatar(t, client) != current || !bytes.Equal(client.Get(current, 200).Body.Bytes(), saved) {
		t.Fatal("failed replacement changed the portrait")
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(saved))
	if err != nil || cfg.Width != 512 || cfg.Height != 256 {
		t.Fatal(cfg, err)
	}

	// Only replacement uploads should be validated during an unrelated edit.
	if _, err := db.Exec("UPDATE avatars SET data=? WHERE user_id=1", oversized); err != nil {
		t.Fatal(err)
	}
	edit := fields()
	edit.Set("user[name]", "Ada Lovelace")
	client.Post(path, edit, 302)
	user, err := accounts.Users.Find(t.Context(), db, 1)
	if err != nil || user.Name != "Ada Lovelace" {
		t.Fatal(user.Name, err)
	}
}
