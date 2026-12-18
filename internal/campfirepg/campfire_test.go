package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
	"golang.org/x/crypto/bcrypt"
)

func TestMain(m *testing.M) {
	if chat.PasswordCost != bcrypt.DefaultCost {
		panic("unexpected default password cost")
	}
	chat.PasswordCost = bcrypt.MinCost
	os.Exit(m.Run())
}

// Membership writes must pass through the room authorization checks.
// Regenerating after a writable configuration change must fail this build.
var (
	_ record.Through[chat.User, chat.Membership, chat.Room] = chat.Users.RoomsThroughMemberships
	_ record.Through[chat.Room, chat.Membership, chat.User] = chat.Rooms.UsersThroughMemberships

	recordsCheckOnce sync.Once
	recordsCheckErr  error
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()
	db := testdb.Postgres(t, os.DirFS("db/migrate"))
	recordsCheckOnce.Do(func() {
		conn, err := db.Acquire(ctx)
		if err != nil {
			recordsCheckErr = err
			return
		}
		defer conn.Release()
		tables, err := schema.Inspect(ctx, conn.Conn(), "public")
		if err != nil {
			recordsCheckErr = err
			return
		}
		config, err := os.ReadFile("grail.json")
		if err != nil {
			recordsCheckErr = err
			return
		}
		var cfg struct {
			Records []struct{ Through []recordgen.Through }
		}
		if err := json.Unmarshal(config, &cfg); err != nil {
			recordsCheckErr = err
			return
		}
		want, err := recordgen.Source("chat", tables, cfg.Records[0].Through...)
		if err != nil {
			recordsCheckErr = err
			return
		}
		got, err := os.ReadFile("chat/records.gen.go")
		if err != nil {
			recordsCheckErr = err
			return
		}
		if !bytes.Equal(got, want) {
			recordsCheckErr = errors.New("run grail db:generate to update chat records")
		}
	})
	check(t, recordsCheckErr)
	return db
}

type browser struct {
	handler http.Handler
	cookies map[string]*http.Cookie
	token   string
}

func newBrowser(h http.Handler) *browser {
	return &browser{handler: h, cookies: map[string]*http.Cookie{}}
}

var csrf = regexp.MustCompile(`name="authenticity_token" value="([^"]+)"`)

func (b *browser) request(path string, fields url.Values, avatar []byte) *httptest.ResponseRecorder {
	return b.requestFile(path, fields, "user[avatar]", "photo.png", avatar)
}

func (b *browser) requestFile(path string, fields url.Values, field, filename string, data []byte) *httptest.ResponseRecorder {
	var body bytes.Buffer
	method, content := "GET", ""
	if fields != nil {
		method = "POST"
		fields.Set("authenticity_token", b.token)
		if data != nil {
			form := multipart.NewWriter(&body)
			for k, values := range fields {
				for _, value := range values {
					form.WriteField(k, value)
				}
			}
			part, _ := form.CreateFormFile(field, filename)
			part.Write(data)
			form.Close()
			content = form.FormDataContentType()
		} else {
			body.WriteString(fields.Encode())
			content = "application/x-www-form-urlencoded"
		}
	}
	r := httptest.NewRequest(method, path, &body)
	r.Header.Set("Content-Type", content)
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	b.handler.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	if m := csrf.FindStringSubmatch(w.Body.String()); m != nil {
		b.token = m[1]
	}
	return w
}

func expect(t *testing.T, w *httptest.ResponseRecorder, status int, target string) {
	t.Helper()
	if w.Code != status || w.Header().Get("Location") != target {
		t.Fatalf("got %d %q, want %d %q", w.Code, w.Header().Get("Location"), status, target)
	}
}
func signup() url.Values {
	return url.Values{"user[name]": {"Ada"}, "user[email_address]": {"Ada@example.org"}, "user[password]": {"secret123456"}, "account[name]": {"Ignored"}, "user[role]": {"bot"}}
}

func TestCredentialForms(t *testing.T) {
	t.Parallel()
	db := database(t)
	b := newBrowser(web.Routes(db))
	expect(t, b.request("/first_run", nil, nil), 200, "")
	for _, key := range []string{"user[name]", "user[email_address]", "user[password]"} {
		form := signup()
		form.Add(key, "")
		expect(t, b.request("/first_run", form, nil), 400, "")
	}
	admin, path := installed(t, db)
	expect(t, b.request("/session/new", nil, nil), 200, "")
	for _, key := range []string{"email_address", "password"} {
		form := url.Values{"email_address": {"ada@example.org"}, "password": {"secret123456"}}
		form.Add(key, "different")
		expect(t, b.request("/session", form, nil), 400, "")
	}
	failed := b.request("/session", url.Values{"email_address": {"a&b@example.org"}, "password": {"never-redisplay"}}, nil)
	expect(t, failed, 401, "")
	if !strings.Contains(failed.Body.String(), `value="a&amp;b@example.org"`) || strings.Contains(failed.Body.String(), "never-redisplay") {
		t.Fatal("failed login should retain only the escaped email")
	}
	form := signup()
	form.Set("user[email_address]", "guest@example.org")
	form.Add("user[name]", "second")
	expect(t, b.request(path, form, nil), 400, "")
	if b.cookies["session_token"] != nil {
		t.Fatal("rejected form started a session")
	}
	expect(t, admin.request("/account", verifySetting(true), nil), 302, "/account/edit")
	expect(t, b.request(path+"/email_verification", url.Values{"email_address": {"guest@example.org", "other@example.org"}}, nil), 400, "")
	expect(t, b.request(path+"?verification_token=a&verification_token=b", nil, nil), 400, "")
	expect(t, b.request(path, url.Values{"verification_token": {"a", "b"}}, nil), 400, "")
}

func TestFirstRun(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	b := newBrowser(web.Routes(db))
	expect(t, b.request("/", nil, nil), 302, "/session/new")
	expect(t, b.request("/session/new", nil, nil), 302, "/first_run")
	expect(t, b.request("/first_run", nil, nil), 200, "")
	oversized, err := os.ReadFile("testdata/oversized.png")
	check(t, err)
	expect(t, b.request("/first_run", signup(), oversized), 302, "/first_run")
	alert := b.request("/first_run", nil, nil)
	if !strings.Contains(alert.Body.String(), "Avatar is too large") {
		t.Fatal("missing avatar alert")
	}
	if strings.Contains(b.request("/first_run", nil, nil).Body.String(), "Avatar is too large") {
		t.Fatal("alert repeated")
	}
	if n, err := chat.Accounts.Count(ctx, db); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	// Force a failure after the account, user and room have been inserted.
	_, err = db.Exec(ctx, "ALTER TABLE memberships ADD CONSTRAINT fail_setup CHECK (false)")
	check(t, err)
	expect(t, b.request("/first_run", signup(), nil), 500, "")
	if n, err := chat.Accounts.Count(ctx, db); err != nil || n != 0 {
		t.Fatal("partial install", n, err)
	}
	_, err = db.Exec(ctx, "ALTER TABLE memberships DROP CONSTRAINT fail_setup")
	check(t, err)
	var picture bytes.Buffer
	check(t, png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 3, 3))))
	expect(t, b.request("/first_run", signup(), picture.Bytes()), 302, "/")
	token := b.cookies["session_token"]
	if token == nil || !token.HttpOnly || token.SameSite != http.SameSiteLaxMode {
		t.Fatal("missing session cookie")
	}
	account, err := chat.Accounts.Find(ctx, db, 1)
	check(t, err)
	if account.Name != "Campfire" || len(account.JoinCode) != 14 {
		t.Fatal("account defaults")
	}
	s, err := chat.Resume(ctx, db, token.Value, chat.Device{})
	check(t, err)
	if s.User.Role != "administrator" || s.TokenDigest == token.Value || s.User.PasswordDigest == "secret123456" {
		t.Fatal("invalid administrator session")
	}
	rooms, err := s.User.AccessibleRooms().All(ctx, db)
	check(t, err)
	if len(rooms) != 1 || rooms[0].Kind != "open" || rooms[0].Name != "All Talk" || rooms[0].CreatorID != s.UserID {
		t.Fatal("first room")
	}
	path := fmt.Sprintf("/rooms/%d", rooms[0].ID)
	expect(t, b.request("/", nil, nil), 302, path)
	room := b.request(path, nil, nil)
	expect(t, room, 200, "")
	if !strings.Contains(room.Body.String(), "All Talk") {
		t.Fatal("room title")
	}
	other, err := chat.Rooms.Create(ctx, db, chat.Rooms.Name.Set("Private"), chat.Rooms.Kind.Set("closed"), chat.Rooms.CreatorID.Set(s.UserID))
	check(t, err)
	expect(t, b.request(fmt.Sprintf("/rooms/%d", other.ID), nil, nil), 302, "/")
	// A claimed last room must still be reachable through membership.
	b.cookies["last_room"] = &http.Cookie{Name: "last_room", Value: fmt.Sprint(other.ID)}
	expect(t, b.request("/", nil, nil), 302, path)
	_, err = chat.Memberships.Create(ctx, db, chat.Memberships.RoomID.Set(other.ID), chat.Memberships.UserID.Set(s.UserID))
	check(t, err)
	expect(t, b.request("/", nil, nil), 302, fmt.Sprintf("/rooms/%d", other.ID))
	avatar := b.request("/users/me/avatar", nil, nil)
	expect(t, avatar, 200, "")
	decoded, err := png.Decode(avatar.Body)
	check(t, err)
	if decoded.Bounds() != image.Rect(0, 0, 3, 3) {
		t.Fatal("wrong avatar")
	}
	expect(t, b.request("/first_run", nil, nil), 302, "/")
	expect(t, b.request("/first_run", signup(), nil), 302, "/")
	expect(t, b.request("/session", url.Values{"_method": {"DELETE"}}, nil), 302, "/")
	if b.cookies["session_token"] != nil {
		t.Fatal("session cookie persisted")
	}
	b.cookies["session_token"] = token
	expect(t, b.request(path, nil, nil), 302, "/session/new")
	login := url.Values{"email_address": {"ada@example.org"}, "password": {"wrong"}}
	expect(t, b.request("/session", login, nil), 403, "")
	expect(t, b.request("/session/new", nil, nil), 200, "")
	expect(t, b.request("/session", login, nil), 401, "")
	login.Set("password", "secret123456")
	expect(t, b.request("/session", login, nil), 302, "/")
	if b.cookies["session_token"].Value == token.Value {
		t.Fatal("session token reused")
	}
	_, err = chat.Users.Update(ctx, db, s.UserID, chat.Users.Status.Set("banned"))
	check(t, err)
	expect(t, b.request(path, nil, nil), 302, "/session/new")
}

func TestSimultaneousSetup(t *testing.T) {
	t.Parallel()
	db := database(t)
	h := web.Routes(db)
	var group sync.WaitGroup
	start := make(chan struct{})
	winners := make(chan bool, 5)
	for i := range 5 {
		b := newBrowser(h)
		expect(t, b.request("/first_run", nil, nil), 200, "")
		group.Go(func() {
			data := signup()
			data.Set("user[email_address]", fmt.Sprintf("person%d@example.org", i))
			<-start
			w := b.request("/first_run", data, nil)
			if w.Code != 302 || w.Header().Get("Location") != "/" {
				t.Errorf("setup returned %d", w.Code)
			}
			if b.cookies["session_token"] != nil {
				winners <- true
			}
		})
	}
	close(start)
	group.Wait()
	if len(winners) != 1 {
		t.Fatalf("got %d administrator cookies", len(winners))
	}
	for _, table := range []string{"accounts", "users", "sessions", "rooms", "memberships"} {
		var n int
		check(t, db.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&n))
		if n != 1 {
			t.Errorf("%s has %d rows", table, n)
		}
	}
}

// Compare with the trace captured by testdata/reference_test.rb in Rails.
// Normalize only the generated room ID.
func TestRailsTrace(t *testing.T) {
	t.Parallel()
	db := database(t)
	b := newBrowser(web.Routes(db))
	var steps [][2]any
	roomPath := regexp.MustCompile(`^/rooms/[0-9]+$`)
	step := func(path string, fields url.Values) string {
		w := b.request(path, fields, nil)
		location := w.Header().Get("Location")
		normalized := roomPath.ReplaceAllString(location, "/rooms/:id")
		steps = append(steps, [2]any{w.Code, normalized})
		return location
	}
	step("/", nil)
	step("/session/new", nil)
	step("/first_run", nil)
	step("/first_run", signup())
	path := step("/", nil)
	if !strings.HasPrefix(path, "/rooms/") {
		t.Fatalf("expected a room, got %q", path)
	}
	step(path, nil)
	step("/session", url.Values{"_method": {"DELETE"}})
	expect(t, b.request("/session/new", nil, nil), 200, "")
	login := url.Values{"email_address": {"ada@example.org"}, "password": {"wrong"}}
	step("/session", login)
	login.Set("password", "secret123456")
	step("/session", login)
	ctx := t.Context()
	account, err := chat.Accounts.First(ctx, db)
	check(t, err)
	user, err := chat.Users.First(ctx, db)
	check(t, err)
	room, err := chat.Rooms.First(ctx, db)
	check(t, err)
	member, err := chat.Memberships.First(ctx, db)
	check(t, err)
	got, err := json.Marshal(map[string]any{"steps": steps, "account": account.Name, "role": user.Role, "room": room.Name, "open": room.Kind == "open", "involvement": member.Involvement})
	check(t, err)
	raw, err := os.ReadFile("testdata/reference.json")
	check(t, err)
	var fixture map[string]any
	check(t, json.Unmarshal(raw, &fixture))
	want, err := json.Marshal(fixture)
	check(t, err)
	if !bytes.Equal(got, want) {
		t.Fatalf("Go %s\nRails %s", got, want)
	}
}

// Interleave a real change between the password check and the session transaction.
type changingUser struct {
	*pgxpool.Pool
	change string
}

func (d changingUser) Begin(ctx context.Context) (pgx.Tx, error) {
	if _, err := d.Exec(ctx, d.change); err != nil {
		return nil, err
	}
	return d.Pool.Begin(ctx)
}

func TestStaleSignIn(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	password := "secret123456"
	_, err := chat.FirstRun(ctx, db, chat.Registration{Name: "Ada", EmailAddress: "ada@example.org", Password: password}, chat.Device{})
	check(t, err)
	for _, change := range []string{"UPDATE users SET status='banned'", "UPDATE users SET status='deactivated'", "UPDATE users SET password_digest='changed'"} {
		_, err = db.Exec(ctx, "UPDATE users SET status='active'")
		check(t, err)
		token, err := chat.SignIn(ctx, changingUser{db, change}, "ada@example.org", password, chat.Device{})
		if !errors.Is(err, chat.ErrUnauthorized) || token != "" {
			t.Fatal("accepted stale credentials", err)
		}
	}
	n, err := chat.Sessions.Count(ctx, db)
	check(t, err)
	if n != 1 {
		t.Fatal("unexpected session count", n)
	}
}

func TestInvalidRegistration(t *testing.T) {
	t.Parallel()
	r := chat.Registration{Name: " ", EmailAddress: "invalid", Password: strings.Repeat("é", 37)}
	_, err := chat.FirstRun(t.Context(), nil, r, chat.Device{})
	var invalid model.Errors[chat.Registration]
	if !errors.As(err, &invalid) || invalid.First("name") == "" || invalid.First("email_address") == "" || invalid.First("password") == "" {
		t.Fatal(err)
	}
}
