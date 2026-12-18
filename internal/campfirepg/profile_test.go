package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"
	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

const profilePath = "/users/me/profile"

func TestProfile(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	old := b.cookies["session_token"].Value
	other, err := chat.SignIn(ctx, db, "ada@example.org", "secret123456", chat.Device{})
	check(t, err)
	edit := func(fields url.Values, avatar []byte, code string) {
		t.Helper()
		fields.Set("_method", "PATCH")
		expect(t, b.request("/users/99/profile", fields, avatar), 302, profilePath)
		if c := b.cookies["profile_alert"]; c == nil || c.Value != code {
			t.Fatal("profile flash", c, code)
		}
		res := b.request(profilePath, nil, nil)
		expect(t, res, 200, "")
		if strings.Contains(res.Body.String(), "secret123456") {
			t.Fatal("credential redisplayed")
		}
	}
	expect(t, b.request(profilePath, nil, nil), 200, "")
	expect(t, b.request(profilePath, url.Values{"_method": {"PATCH"}, "user[name]": {"Ada", "Other"}}, nil), 400, "")
	edit(url.Values{"user[name]": {"Hidden"}, "user[password]": {"other"}}, nil, "challenge")
	edit(url.Values{"user[bio]": {"Hidden"}, "user[email_address]": {"new@example.org"}, "user[password_challenge]": {"wrong"}}, nil, "wrong")
	edit(url.Values{"user[email_address]": {strings.Repeat("Ⱥ", 323) + "@example.org"}, "user[password_challenge]": {"secret123456"}}, nil, "email_address")
	edit(url.Values{"user[bio]": {"bad\x00"}}, nil, "bio")
	edit(url.Values{"user[name]": {"bad\xff"}}, nil, "name")
	edit(url.Values{"user[name]": {"Hidden"}}, []byte("bad"), "avatar")
	before, err := chat.Users.Find(ctx, db, 1)
	check(t, err)
	if before.Name != "Ada" || before.Bio != "" || before.EmailAddress != "ada@example.org" {
		t.Fatal("rejected change persisted")
	}
	edit(url.Values{"user[name]": {"Ada L"}, "user[email_address]": {" ADA@example.org "}, "user[bio]": {"<b>Bio</b>"}, "user[password]": {""}, "user[role]": {"bot"}, "user[status]": {"banned"}}, nil, "saved")
	edit(url.Values{"user[email_address]": {"new@example.org"}, "user[password_challenge]": {"secret123456"}}, nil, "saved")
	for _, token := range []string{old, other} {
		session, err := chat.Resume(ctx, db, token, chat.Device{})
		check(t, err)
		u := session.User
		if u.Name != "Ada L" || u.Bio != "<b>Bio</b>" || u.Role != "administrator" || u.EmailAddress != "new@example.org" || u.PasswordDigest != before.PasswordDigest {
			t.Fatal("partial edit lost or widened")
		}
	}
	ws := socketServer(t, db)(b)
	var frame struct {
		Type, Reason string
		Reconnect    bool
	}
	check(t, wsjson.Read(ctx, ws, &frame))
	if frame.Type != "welcome" {
		t.Fatal(frame)
	}
	var picture bytes.Buffer
	check(t, png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 1024, 768))))
	edit(url.Values{"user[password]": {"a new secret123456"}, "user[password_challenge]": {"secret123456"}, "user[bio]": {""}}, picture.Bytes(), "saved")
	for {
		check(t, wsjson.Read(ctx, ws, &frame))
		if frame.Type != "ping" {
			break
		}
	}
	if frame.Type != "disconnect" || frame.Reason != "remote" || !frame.Reconnect {
		t.Fatal(frame)
	}
	for _, token := range []string{old, other} {
		if _, err := chat.Resume(ctx, db, token, chat.Device{}); !errors.Is(err, chat.ErrUnauthorized) {
			t.Fatal("old session survived", err)
		}
	}
	s, err := chat.Resume(ctx, db, b.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	if s.User.Bio != "" || s.User.Name != "Ada L" {
		t.Fatal("clear bio or preserve name failed")
	}
	avatar := b.request("/users/me/avatar", nil, nil)
	expect(t, avatar, 200, "")
	size, err := png.DecodeConfig(avatar.Body)
	check(t, err)
	if size.Width != 512 || size.Height != 384 {
		t.Fatalf("unexpected avatar dimensions %dx%d", size.Width, size.Height)
	}
	count, err := chat.Sessions.Count(ctx, db)
	check(t, err)
	if count != 1 {
		t.Fatal(count)
	}
	_, err = chat.SignIn(ctx, db, "new@example.org", "a new secret123456", chat.Device{})
	check(t, err)
}

func TestProfileRotationBoundary(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	s, err := chat.Resume(ctx, db, b.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	_, err = db.Exec(ctx, "ALTER TABLE sessions ADD CONSTRAINT rotation_fault CHECK (user_agent <> 'reject')")
	check(t, err)
	name := "Changed"
	p := chat.Profile{Name: &name, Password: "new password", Challenge: "secret123456"}
	rotation, err := p.Save(ctx, db, s, chat.Device{UserAgent: "reject"})
	if !record.Constraint(err, record.CheckViolation, "rotation_fault") || rotation.Token != "" || len(rotation.Revoked) != 0 {
		t.Fatal("rotation outcome escaped rollback", err)
	}
	unchanged, err := chat.Resume(ctx, db, b.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	if unchanged.User.Name != s.User.Name || unchanged.User.PasswordDigest != s.User.PasswordDigest {
		t.Fatal("partial profile commit")
	}
	barrier := &signupBarrier{Pool: db, ready: make(chan struct{})}
	type result struct {
		rotation chat.SessionRotation
		err      error
	}
	done := make(chan result, 2)
	for range 2 {
		go func() { rotation, err := p.Save(ctx, barrier, s, chat.Device{}); done <- result{rotation, err} }()
	}
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, chat.ErrUnauthorized) || loser.rotation.Token != "" || len(winner.rotation.Revoked) != 1 || winner.rotation.Revoked[0] != s.ID {
		t.Fatal(winner.err, loser.err)
	}
	next, err := chat.Resume(ctx, db, winner.rotation.Token, chat.Device{})
	check(t, err)
	if next.User.Name != name || next.User.PasswordDigest == s.User.PasswordDigest {
		t.Fatal("missing change")
	}
}

func TestProfileChallengeBudget(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	post := func(name, challenge, want string) {
		t.Helper()
		values := url.Values{"_method": {"PUT"}, "user[name]": {name}, "user[password_challenge]": {challenge}}
		if challenge != "" {
			values.Set("user[password]", "replacement")
		}
		expect(t, b.request(profilePath, values, nil), 302, profilePath)
		if c := b.cookies["profile_alert"]; c == nil || c.Value != want {
			t.Fatal("challenge outcome", c, want)
		}
	}
	for range 10 {
		post("bad", " ", "wrong")
	}
	post("bad", "secret123456", "limited")
	post("good", "", "saved")
	u, err := chat.Users.Find(t.Context(), db, 1)
	check(t, err)
	if u.Name != "good" {
		t.Fatal("unchallenged edit blocked")
	}
	_, err = chat.SignIn(t.Context(), db, u.EmailAddress, "secret123456", chat.Device{})
	check(t, err)
}

func TestProfileChangeAttribution(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	ctx := t.Context()
	s, err := chat.Resume(ctx, db, b.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	users := chat.Users
	edit, err := users.Find(ctx, db, s.UserID)
	check(t, err)
	_, err = users.Update(ctx, db, s.UserID, users.PasswordDigest.Set("concurrent reset"))
	check(t, err)
	edit.Name = "new name"
	changes := users.Changes(edit)
	saved, err := users.Save(ctx, db, edit)
	check(t, err)
	if !changes.Changed(users.Name) || changes.Changed(users.PasswordDigest) || users.Changes(saved).Any() {
		t.Fatal("wrong edit attribution", changes.Names())
	}
	if saved.PasswordDigest != "concurrent reset" || !users.Diff(&edit, &saved).Changed(users.PasswordDigest) {
		t.Fatal("expected the concurrent reset in the refreshed row")
	}
}

func TestProfilePreservesConcurrentFields(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	ctx := t.Context()
	s, err := chat.Resume(ctx, db, b.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	_, err = chat.Users.Update(ctx, db, s.UserID, chat.Users.Bio.Set("concurrent"))
	check(t, err)
	name := "new name"
	edit := chat.Profile{Name: &name}
	_, err = edit.Save(ctx, db, s, chat.Device{})
	check(t, err)
	current, err := chat.Users.Find(ctx, db, s.UserID)
	check(t, err)
	if current.Bio != "concurrent" || current.Name != name || s.User.Name == name {
		t.Fatal("lost omitted field or changed caller snapshot")
	}
	_, err = chat.Sessions.Destroy(ctx, db, s.ID)
	check(t, err)
	name = "revoked"
	if _, err := edit.Save(ctx, db, s, chat.Device{}); !errors.Is(err, chat.ErrUnauthorized) {
		t.Fatal("accepted revoked session", err)
	}
}

func TestProfileDeliveryFailure(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	ctx := t.Context()
	old := b.cookies["session_token"].Value
	// Fail every notification in this disposable database after the commit.
	_, err := db.Exec(ctx, "ALTER TABLE grail_cable.messages ADD CONSTRAINT no_delivery CHECK (false) NOT VALID")
	check(t, err)
	values := url.Values{"_method": {"PATCH"}, "user[password]": {"updated password"}, "user[password_challenge]": {"secret123456"}}
	expect(t, b.request(profilePath, values, nil), 302, profilePath)
	expect(t, b.request(profilePath, nil, nil), 200, "")
	if _, err := chat.Resume(ctx, db, old, chat.Device{}); !errors.Is(err, chat.ErrUnauthorized) {
		t.Fatal("realtime failure preserved revoked session", err)
	}
}

func TestProfileEmailConflict(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	ctx := t.Context()
	_, err := chat.Users.Create(ctx, db, chat.Users.Name.Set("Other"), chat.Users.EmailAddress.Set("other@example.org"), chat.Users.PasswordDigest.Set("disabled"))
	check(t, err)
	old := b.cookies["session_token"].Value
	values := url.Values{"_method": {"PATCH"}, "user[name]": {"Changed"}, "user[password]": {"changed password"}, "user[email_address]": {"OTHER@example.org"}, "user[password_challenge]": {"secret123456"}}
	expect(t, b.request(profilePath, values, nil), 302, profilePath)
	if c := b.cookies["profile_alert"]; c == nil || c.Value != "taken" {
		t.Fatal("expected email conflict", c)
	}
	session, err := chat.Resume(ctx, db, old, chat.Device{})
	check(t, err)
	if session.User.Name != "Ada" || session.User.EmailAddress != "ada@example.org" {
		t.Fatal("partial edit persisted")
	}
}

// A BEFORE trigger can cause the same unique violation as a submitted
// duplicate, even when the generated UPDATE doesn't include email_address.
func TestProfileUnchangedEmailConflict(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	ctx := t.Context()
	_, err := chat.Users.Create(ctx, db, chat.Users.Name.Set("Other"), chat.Users.EmailAddress.Set("other@example.org"), chat.Users.PasswordDigest.Set("disabled"))
	check(t, err)
	_, err = db.Exec(ctx, `CREATE FUNCTION rewrite_email() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN NEW.email_address := 'other@example.org'; RETURN NEW; END $$;
 CREATE TRIGGER rewrite_email BEFORE UPDATE OF name ON users
 FOR EACH ROW EXECUTE FUNCTION rewrite_email()`)
	check(t, err)
	var reports []report.Event
	handler := b.handler
	b.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCtx := report.WithSubscriber(r.Context(), "test", func(_ context.Context, e report.Event) { reports = append(reports, e) })
		handler.ServeHTTP(w, r.WithContext(requestCtx))
	})
	for _, email := range []string{"", " ADA@EXAMPLE.ORG "} {
		values := url.Values{"_method": {"PATCH"}, "user[name]": {"Changed"}}
		if email != "" {
			values.Set("user[email_address]", email)
		}
		reports = nil
		w := b.request(profilePath, values, nil)
		expect(t, w, 500, "")
		if b.cookies["profile_alert"] != nil || strings.Contains(w.Body.String(), "other@example.org") {
			t.Fatal("exposed conflict to the user", email, w.Body.String())
		}
		if len(reports) != 1 || reports[0].Handled || !record.Constraint(reports[0].Err, record.UniqueViolation, "users_email_address_key") {
			t.Fatal("missing native failure", email, reports)
		}
	}
	s, err := chat.Resume(ctx, db, b.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	if s.User.Name != "Ada" || s.User.EmailAddress != "ada@example.org" {
		t.Fatal("partial profile edit persisted")
	}
}

func TestProfileAcrossTabs(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	expect(t, b.request("/session", url.Values{"_method": {"DELETE"}}, nil), 302, "/")
	expect(t, b.request("/session/new", nil, nil), 200, "")
	expect(t, b.request("/session", url.Values{"email_address": {"ada@example.org"}, "password": {"secret123456"}}, nil), 302, "/")
	expect(t, b.request(profilePath, nil, nil), 200, "")
	// Tabs share the cookie jar, but each open form retains its own token.
	stale := b.token
	old := b.cookies["session_token"]
	expect(t, b.request(profilePath, url.Values{"_method": {"PATCH"}, "user[password]": {"new password"}, "user[password_challenge]": {"secret123456"}}, nil), 302, profilePath)
	if current := b.cookies["session_token"]; current == nil || current.Value == old.Value {
		t.Fatal("session did not rotate")
	}
	update := url.Values{"_method": {"PATCH"}, "user[name]": {"stale edit"}}
	for _, page := range []struct {
		path   string
		notice bool
	}{{"/account/edit", false}, {profilePath, true}, {profilePath, false}} {
		res := b.request(page.path, nil, nil)
		expect(t, res, 200, "")
		if strings.Contains(res.Body.String(), "Settings saved.") != page.notice {
			t.Fatalf("wrong flash on %s, expected notice %t", page.path, page.notice)
		}
	}
	// The new session now has a valid CSRF cookie. The other tab still
	// holds the pre-rotation form token.
	current := b.token
	b.token = stale
	expect(t, b.request(profilePath, update, nil), 403, "")
	b.token = current

	// A second tab logs out. The shared jar loses both cookies. Replaying
	// the complete pre-logout request separately must also fail on the server.
	replay := newBrowser(b.handler)
	replay.token = b.token
	for name, c := range b.cookies {
		replay.cookies[name] = c
	}
	expect(t, b.request("/session", url.Values{"_method": {"DELETE"}}, nil), 302, "/")
	expect(t, b.request(profilePath, update, nil), 403, "")
	expect(t, replay.request(profilePath, update, nil), 302, "/session/new")
	if replay.cookies["session_token"] != nil {
		t.Fatal("revoked cookie retained")
	}
	user, err := chat.Users.Find(t.Context(), db, 1)
	check(t, err)
	if user.Name != "Ada" {
		t.Fatal(user.Name)
	}
}

func TestAvatarLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	b, _ := installed(t, db)
	const path = "/users/me/avatar"
	photo := func(width int) []byte {
		var data bytes.Buffer
		check(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, width, 1))))
		return data.Bytes()
	}
	width := func(want int) {
		t.Helper()
		res := b.request(path, nil, nil)
		expect(t, res, 200, "")
		cfg, err := png.DecodeConfig(res.Body)
		check(t, err)
		if cfg.Width != want {
			t.Fatalf("avatar width %d, want %d", cfg.Width, want)
		}
	}
	upload := func(data []byte) {
		t.Helper()
		expect(t, b.request(profilePath, url.Values{"_method": {"PATCH"}}, data), 302, profilePath)
	}
	upload(photo(2))
	upload([]byte("incomplete"))
	width(2)

	s, err := chat.Resume(ctx, db, b.cookies["session_token"].Value, chat.Device{})
	check(t, err)
	abort := errors.New("abort after replacement")
	err = record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		change := chat.Profile{Avatar: photo(3)}
		if _, err := change.Save(ctx, tx, s, chat.Device{}); err != nil {
			return err
		}
		staged, err := chat.Avatars.Find(ctx, tx, s.UserID)
		check(t, err)
		cfg, err := png.DecodeConfig(bytes.NewReader(staged.Data))
		check(t, err)
		if cfg.Width != 3 {
			t.Fatal("replacement missing inside transaction")
		}
		width(2)
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	width(2)
	upload(photo(4))
	width(4)
	token, err := chat.SignIn(ctx, db, "ada@example.org", "secret123456", chat.Device{})
	check(t, err)
	revoked, err := chat.Resume(ctx, db, token, chat.Device{})
	check(t, err)
	_, err = chat.Sessions.Where(chat.Sessions.ID.Eq(revoked.ID)).DeleteAll(ctx, db)
	check(t, err)
	if err := revoked.RemoveAvatar(ctx, db); !errors.Is(err, chat.ErrUnauthorized) {
		t.Fatal("revoked session could remove avatar", err)
	}
	remove := url.Values{"_method": {"DELETE"}}
	expect(t, b.request("/users/99/avatar", remove, nil), 405, "")
	width(4)
	for range 2 {
		expect(t, b.request(path, remove, nil), 302, profilePath)
		expect(t, b.request(path, nil, nil), 302, "/assets/default-avatar.svg")
	}
}
