package web_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func addPerson(t *testing.T, db *sql.DB, name string, i int) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users(name,email_address,password_digest) VALUES(?,?,'unused')`, name, fmt.Sprintf("picker%d@example.org", i)); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserRestartPing(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, ada, david := roomMembers(t, "David")
	db.SetMaxOpenConns(4)
	runRoomBrowser(t, db, "restart-ping", ada, david)
	poll, registerErr := chat.RoomCleanup(sqlite.Wrap(db))
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if worked, err := poll(t.Context()); !worked || err != nil {
		t.Fatal(worked, err)
	}
	var old, members, messages int
	err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM rooms WHERE id=2),
 (SELECT count(*) FROM memberships WHERE room_id=3),
 (SELECT count(*) FROM messages WHERE room_id=3)`).Scan(&old, &members, &messages)
	if err != nil || old != 0 || members != 2 || messages != 1 {
		t.Fatal(old, members, messages, err)
	}
}

func TestBrowserGroupPing(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, ada, david := roomMembers(t, "David")
	records := sqlite.Wrap(db)
	ctx := t.Context()
	invite, err := accounts.Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	jason, err := (accounts.MailLinks{}).Join(ctx, records, invite.Code, "", accounts.Registration{
		Name: "Jason", Email: "jason@example.org", Password: "other secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "group-ping", ada, david, jason)
}

func TestBrowserRoomPeople(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	names := []string{"Mary Ann Lee", "Mary Brown", "Sean O'Brien", "Dr. Who", "3D Studio", `Dwayne "The Rock" Johnson`, "Давид", "Jason", "Renée O'Neil", "Alex Jason", "Ajas"}
	for i, name := range names {
		addPerson(t, db, name, i)
	}
	for i := range 13 {
		addPerson(t, db, fmt.Sprintf("Person %d", i), len(names)+i)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET bio='Design & research' WHERE name='Mary Ann Lee'"); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "room-people", token)
}

func TestRoomPeople(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	s := signedIn(t, app, token)
	// Rails counts User.active for both forms. Inactive accounts must
	// neither appear in the picker nor push it past the search threshold.
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users(name,email_address,password_digest,status)
 VALUES('Inactive','inactive@example.org','unused','deactivated')`); err != nil {
		t.Fatal(err)
	}
	for i := range 17 {
		addPerson(t, db, "Person", i)
	}
	for _, n := range []int{20, 21} {
		addPerson(t, db, "Person", n)
		open := s.Get("/rooms/opens/new", 200).Body.String()
		if strings.Contains(open, "<people-filter") != (n > 20) || strings.Contains(open, "user_ids[]") || strings.Count(open, "data-person") != n {
			t.Fatalf("wrong open room directory for %d people", n)
		}
		body := s.Get("/rooms/closeds/new", 200).Body.String()
		if strings.Contains(body, "<people-filter") != (n > 20) || !strings.Contains(body, `type="hidden" name="user_ids[]" value="1"`) || strings.Count(body, `name="user_ids[]"`) != n {
			t.Fatalf("wrong membership controls for %d people", n)
		}
	}
}

func TestRoomSuggestionPages(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	for i := range 24 {
		addPerson(t, db, "Straße", i)
	}
	// Include one banned member and leave the last person outside the room.
	if _, err := db.ExecContext(t.Context(), `INSERT INTO memberships(room_id,user_id) SELECT 1,id FROM users WHERE id BETWEEN 3 AND 25;
 UPDATE users SET status='banned' WHERE id=25`); err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/autocompletable/users.json?filter=STRASSE&query=ignored&room_id=1"
	const next = "/autocompletable/users.json?filter=STRASSE&page=2&query=ignored&room_id=1"
	id := int64(3)
	for _, url := range []string{path, next} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", url, nil)
		req.Header.Set("Accept", "text/html")
		res := client.Do(req, 200)
		if strings.Contains(strings.Join(res.Header().Values("Vary"), ","), "Accept") {
			t.Fatal("explicit JSON route varied by Accept")
		}
		var rows []struct {
			Value int64 `json:"value"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		size, link := 2, ""
		if url == path {
			size, link = 20, "<http://campfire.example"+next+`>; rel="next"`
		}
		if len(rows) != size || res.Header().Get("X-Total-Count") != "22" || res.Header().Get("Link") != link {
			t.Fatal(url, len(rows), res.Header())
		}
		for _, row := range rows {
			if row.Value != id {
				t.Fatalf("got user %d, want %d", row.Value, id)
			}
			id++
		}
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1 AND room_id=1"); err != nil {
		t.Fatal(err)
	}
	client.Get(next, 404)
}

func TestPingSuggestions(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	addPerson(t, db, "Давид", 1)
	for i := range 21 {
		addPerson(t, db, "Visitor", i+2)
	}
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	const path = "/autocompletable/users"
	webtest.New(t, app, "http://campfire.example").Get(path, 302)
	s := signedIn(t, app, token)
	page := s.Get(path+"?filter=ДАВ&query=ignored", 200)
	if !strings.Contains(page.Body.String(), `<lexxy-prompt-item search="Давид"`) || !strings.Contains(strings.Join(page.Header().Values("Vary"), ","), "Accept") {
		t.Fatal("missing HTML prompt or format validator", page.Header(), page.Body)
	}
	getJSON := func(query string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", path+"?"+query, nil)
		r.Header.Set("Accept", "application/json")
		return s.Do(r, status)
	}
	second := s.Get(path+"?filter=visitor&page=2", 200)
	if body := s.Get(path+"?query=%C2%A0", 200).Body.String(); strings.Count(body, "<lexxy-prompt-item ") != 20 {
		t.Error("blank query hid the HTML directory")
	}
	if page := getJSON("filter=+&query=%C2%A0%09", 200); page.Header().Get("X-Total-Count") != "24" {
		t.Error("blank fallback query hid the JSON directory", page.Header())
	}
	if strings.Count(second.Body.String(), "<lexxy-prompt-item ") != 1 || second.Header().Get("X-Total-Count") != "" {
		t.Fatal(second.Header(), second.Body)
	}
	refuse := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
	refuse.Header.Set("Accept", "image/png")
	s.Do(refuse, 406)
	getJSON("room_id=%ZZ", 400)
	s.Get(path+"?room_id=1;filter=visitor", 400)
	for _, q := range []string{"0", "-1", "bad", "1&room_id=2", "&room_id=1", "999"} {
		getJSON("room_id="+q, 404)
	}
	for _, tc := range []struct {
		query string
		name  string
		count int
	}{
		{query: "query=дав", count: 1, name: "Давид"},
		{query: "query=Д_В%25Д", count: 1, name: "Давид"},
		{query: "room_id=&query=дав", count: 1, name: "Давид"},
		{query: "room_id=+%C2%A0&query=дав", count: 1, name: "Давид"},
		{query: "filter=+&query=дав", count: 1, name: "Давид"},
		{query: "query=+Давид+", count: 0, name: ""},
		{query: "query=visitor", count: 20, name: "Visitor"},
		{query: "query=visitor&page=2", count: 1, name: "Visitor"},
		{query: "query=visitor&page=3", count: 0, name: "Visitor"},
		{query: "room_id=1&filter=ДАВ", count: 0, name: ""},
		{query: "room_id=1&query=keV", count: 1, name: "<em>Kevin</em>"},
	} {
		res := getJSON(tc.query, 200)
		if tc.name == "Visitor" {
			next := ""
			if tc.count == 20 {
				next = `<http://campfire.example/autocompletable/users?page=2&query=visitor>; rel="next"`
			}
			if res.Header().Get("X-Total-Count") != "21" || res.Header().Get("Link") != next {
				t.Fatal(res.Header())
			}
		}
		body := res.Body.Bytes()
		var rows []struct {
			Name   string `json:"name"`
			Avatar string `json:"avatar_url"`
			Token  string `json:"sgid"`
			Value  int64  `json:"value"`
		}
		if err := json.Unmarshal(body, &rows); err != nil || rows == nil || len(rows) != tc.count {
			t.Fatalf("%s: %v %s", tc.query, err, body)
		}
		for _, r := range rows {
			if r.Value == 0 || r.Name != tc.name || r.Token == "" || !strings.HasPrefix(r.Avatar, "/users/") {
				t.Fatal(tc.query, r)
			}
		}
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1 AND room_id=1"); err != nil {
		t.Fatal(err)
	}
	getJSON("room_id=1", 404)
	s.Get(path+"?room_id=1", 404)
	if strings.Contains(s.Get("/rooms/directs/new", 200).Body.String(), "Visitor") || !strings.Contains(s.Get("/rooms/directs/new?list=1", 200).Body.String(), "Visitor") {
		t.Fatal("only the fallback should load the directory")
	}
}

func TestSidebarPings(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	for i := range 24 {
		addPerson(t, db, fmt.Sprintf("Visitor %d", i), i)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET role='bot' WHERE id=3; UPDATE users SET status='banned' WHERE id=4; UPDATE users SET status='deactivated' WHERE id=5"); err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	check := func(count int, first ...int) {
		t.Helper()
		html := client.Get("/users/me/sidebar", 200).Body.String()
		if strings.Contains(html, "authenticity_token") || strings.Count(html, `name="user_ids[]"`) != count {
			t.Fatalf("want %d suggestions without tokens: %s", count, html)
		}
		for _, id := range first {
			_, tail, ok := strings.Cut(html, `name="user_ids[]" value="`)
			if !ok || !strings.HasPrefix(tail, fmt.Sprintf(`%d"`, id)) {
				t.Fatalf("expected next suggestion %d in %s", id, html)
			}
			html = tail
		}
	}
	check(19, 2, 3, 6, 7)
	start := func(ids ...int64) {
		t.Helper()
		if _, err := (chat.RoomChange{Type: chat.Direct, Users: ids}).Save(t.Context(), events.Store{DB: records}, 1, 0); err != nil {
			t.Fatal(err)
		}
	}
	start(2, 6)
	check(16, 3, 7)
	start(6, 7)
	check(15, 3, 8)
	start(8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23)
	check(0)
}

func TestSidebarRevalidation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	create := func(change chat.RoomChange) int64 {
		t.Helper()
		room, err := change.Save(ctx, store, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		return room.ID
	}
	shared := create(chat.RoomChange{Type: chat.Open, Name: "aardvark"})
	pair := create(chat.RoomChange{Type: chat.Direct, Users: []int64{2}})
	self := create(chat.RoomChange{Type: chat.Direct})
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	post := func(room int64) {
		t.Helper()
		_, err := (chat.Draft{Body: "Hello"}).Publish(ctx, store, room, 2, func(chat.Post) ([]byte, error) { return []byte("post"), nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	post(pair)
	post(1)
	// Give the self conversation a newer timestamp without relying on sleeps.
	if _, err := db.ExecContext(t.Context(), "UPDATE rooms SET updated_at=id"); err != nil {
		t.Fatal(err)
	}
	check := func(tag string, ids ...int64) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/users/me/sidebar", nil)
		r.Header.Set("If-None-Match", tag)
		page := client.Do(r, 200)
		body := page.Body.String()
		for _, id := range ids {
			_, rest, ok := strings.Cut(body, fmt.Sprintf(`data-room="%d"`, id))
			row, tail, closed := strings.Cut(rest, "</div>")
			if !ok || !closed || strings.Contains(row, `class="unread"`) != (id == pair || id == 1) {
				t.Fatalf("unexpected order or unread marker for room %d: %s", id, page.Body)
			}
			body = tail
		}
		next := page.Header().Get("ETag")
		if next == "" || next == tag {
			t.Fatal("missing or stale sidebar validator")
		}
		return next
	}
	tag := check("", self, pair, shared, 1)
	post(pair)
	check(tag, pair, self, shared, 1)
}
