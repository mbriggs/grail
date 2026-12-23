package web_test

import (
	"bytes"
	"html"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBrowserPortraitUpdates(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, author, reader := twoReaders(t)
	runRoomBrowser(t, db, "portrait-updates", author, reader)
}

func TestPortrait(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada Lovelace", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(ctx, `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'Hi','a',1);
 INSERT INTO boosts(message_id,booster_id,content,created_at) VALUES(1,1,'Bravo',1)`); execErr != nil {
		t.Fatal(execErr)
	}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := signedIn(t, app, token)
	src := regexp.MustCompile(`src="(/users/[^"]+/avatar\?v=[^"]+)"`)
	link := func() string {
		t.Helper()
		body := client.Get("/messages/1/boosts", 200).Body.String()
		m := src.FindStringSubmatch(body)
		if m == nil {
			t.Fatal(body)
		}
		return html.UnescapeString(m[1])
	}
	checkPerson := func(want string) {
		t.Helper()
		for _, path := range []string{"/account/edit", "/account/users", "/users/1", "/rooms/1", "/rooms/1/messages/1"} {
			markup := client.Get(path, 200).Body.String()
			if strings.HasPrefix(path, "/rooms/") {
				markup, _, _ = strings.Cut(markup, `class="boosts"`)
			}
			m := src.FindStringSubmatch(markup)
			if m == nil || html.UnescapeString(m[1]) != want {
				t.Fatalf("stale or missing portrait on %s", path)
			}
		}
	}
	old := link()
	checkPerson(old)
	guest := webtest.New(t, app, origin)
	guest.Get(old, 302)
	client.Get("/users/1/avatar", 404)
	client.Get(strings.Replace(old, "/users/", "/users/x", 1), 404)
	matches, err := (chat.UserSearch{RoomID: 1, Query: "Ada"}).Suggestions(ctx, records, 1)
	if err != nil || len(matches.Users) != 1 {
		t.Fatal(matches, err)
	}
	client.Get("/users/"+matches.Users[0].Token+"/avatar", 404)
	checkPrivate := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		res := client.Get(path, 200)
		tag := res.Header().Get("ETag")
		if tag == "" || res.Header().Get("Cache-Control") != "private, no-cache" || res.Header().Get("Set-Cookie") != "" {
			t.Fatal(res.Header())
		}
		request := func() *http.Request {
			req := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
			req.Header.Set("If-None-Match", tag)
			return req
		}
		same := client.Do(request(), 304)
		if same.Header().Get("Cache-Control") != "private, no-cache" || same.Header().Get("ETag") != tag || same.Body.Len() != 0 {
			t.Fatal(same.Header())
		}
		guest.Do(request(), 302)
		return res
	}
	response := checkPrivate(old)
	h := response.Header()
	if h.Get("Content-Security-Policy") != "default-src 'none'; sandbox" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing SVG response protections", h)
	}
	if h.Get("Content-Type") != "image/svg+xml" || !strings.Contains(response.Body.String(), ">AL</text>") || !strings.Contains(response.Body.String(), `fill="#BF7C2A"`) {
		t.Fatal(h, response.Body)
	}
	revalidate := func(status int) []byte {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "GET", old, nil)
		req.Header.Set("If-None-Match", h.Get("ETag"))
		return client.Do(req, status).Body.Bytes()
	}
	update := func(edit accounts.ProfileEdit) {
		t.Helper()
		if _, updateProfileErr := accounts.UpdateProfile(ctx, events.Store{DB: records}, 1, token, edit); updateProfileErr != nil {
			t.Fatal(updateProfileErr)
		}
	}
	name := "Éda <Grace> O'Neil"
	update(accounts.ProfileEdit{Name: &name})
	if link() == old || !bytes.Contains(revalidate(200), []byte(">GON</text>")) {
		t.Fatal("stale initials")
	}
	var previous string
	for _, file := range []string{"assets/campfire-icon.png", "assets/app-icon-192.png"} {
		data, readFileErr := fs.ReadFile(os.DirFS("."), file)
		if readFileErr != nil {
			t.Fatal(readFileErr)
		}
		update(accounts.ProfileEdit{Avatar: data})
		current := link()
		checkPerson(current)
		if current == old || current == previous || !bytes.Equal(revalidate(200), data) {
			t.Fatal("stale portrait")
		}
		photo := checkPrivate(current)
		if photo.Header().Get("Content-Type") != "image/png" || !bytes.Equal(photo.Body.Bytes(), data) {
			t.Fatal(photo.Header())
		}
		previous = current
	}
	update(accounts.ProfileEdit{Avatar: []byte("invalid")})
	if !bytes.Contains(revalidate(200), []byte(">GON</text>")) {
		t.Fatal("missing fallback")
	}

	if _, execErr := db.ExecContext(ctx, `INSERT INTO users(name,email_address,password_digest,role) VALUES('Bot','bot@example.org','x','bot');
 UPDATE boosts SET booster_id=2`); execErr != nil {
		t.Fatal(execErr)
	}
	bot, err := os.ReadFile("assets/default-bot-avatar.svg")
	if err != nil || !bytes.Equal(checkPrivate(link()).Body.Bytes(), bot) {
		t.Fatal("bot fallback", err)
	}
}
