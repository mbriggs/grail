package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/migrate"
)

func TestSearchFilteredMarkup(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	installed(t, db)
	u := chat.User{ID: 1}
	post := chat.Post{Rich: true, Body: "<pre>alpha\n<!-- cut -->beta\n<action-text-attachment></action-text-attachment>gamma</pre>"}
	m, err := u.Post(ctx, db, 1, post)
	check(t, err)
	assertSearch := func(stage string) {
		t.Helper()
		rows, err := u.SearchMessages(ctx, db, "beta")
		check(t, err)
		if len(rows) != 1 || rows[0].ID != m.ID || rows[0].Body != "alpha\nbeta\ngamma" || rows[0].BodyHtml != "<pre>alpha\nbeta\ngamma</pre>" {
			t.Errorf("%s: search returned %+v", stage, rows)
		}
	}
	assertSearch("post")
	post.Body = m.BodyHtml
	check(t, u.ReviseMessage(ctx, db, 1, m.ID, post))
	assertSearch("unchanged edit")
}

func TestSearches(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	b, _ := installed(t, db)
	expect(t, newBrowser(web.Routes(db)).request("/searches?q=hello", nil, nil), 302, "/session/new")
	index := b.request("/searches", nil, nil)
	expect(t, index, 200, "")
	if strings.Contains(index.Body.String(), "<article") {
		t.Fatal("initial results")
	}
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES ('Bea','bea@example.org','unused');
 INSERT INTO rooms(name,kind,creator_id) VALUES ('Private','closed',2);
 INSERT INTO messages(room_id,creator_id,body) VALUES (1,1,'Hello world! <sample>'),(1,1,'Salt and pepper');
 INSERT INTO messages(room_id,creator_id,body) SELECT 2,2,'Hello private' FROM generate_series(1,1100);
 INSERT INTO searches(user_id,query) VALUES (2,'private term')`)
	check(t, err)
	paths := []string{"/searches", "/rooms/1", "/rooms/1/messages"}
	for _, test := range []struct {
		q, text string
		count   int
	}{
		{"hello", "Hello world! &lt;sample&gt;", 1}, {"salt AND", "Salt and pepper", 1}, {"AND", "Salt and pepper", 1}, {"OR", "", 0}, {"NOT", "", 0}, {"!!!", "", 0},
		{"\x00", "", 0}, {"hello\x00world", "Hello world!", 1}, {"hello...world", "Hello world!", 1},
	} {
		for _, path := range paths {
			page := b.request(path+"?q="+url.QueryEscape(test.q), nil, nil)
			// The room controllers reject NUL before dispatch (D128).
			// The standalone HTTP handler still exercises SearchTerm's
			// punctuation rules on the same input.
			if path != "/searches" && strings.ContainsRune(test.q, 0) {
				expect(t, page, 400, "")
				continue
			}
			if path == "/rooms/1/messages" && test.count == 0 {
				expect(t, page, 204, "")
				continue
			}
			expect(t, page, 200, "")
			html := page.Body.String()
			if strings.Count(html, "<article id=") != test.count || !strings.Contains(html, test.text) || strings.Contains(html, "private") {
				t.Fatalf("%s search for %q: %s", path, test.q, html)
			}
		}
	}
	for _, path := range paths {
		invalid := 400
		if path == "/searches" {
			invalid = 422
		}
		expect(t, b.request(path+"?q=%FF", nil, nil), invalid, "")
		long := strings.Repeat(" ", 1024) + "x"
		expect(t, b.request(path+"?q="+url.QueryEscape(long), nil, nil), 422, "")
	}
	count, err := chat.Searches.Count(ctx, db)
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
	submit := func(term string) url.Values { return url.Values{"q": {term}} }
	expect(t, b.request("/searches", submit("hello...world!"), nil), 303, "/searches?q=hello+world")
	expect(t, b.request("/searches", submit("???"), nil), 422, "")
	expect(t, b.request("/searches", submit(strings.Repeat("a", 1025)), nil), 422, "")
	recent := b.request("/searches", nil, nil)
	if !strings.Contains(recent.Body.String(), "hello world") {
		t.Fatal(recent.Body.String())
	}
	_, err = db.Exec(ctx, `INSERT INTO messages(room_id,creator_id,body)
 SELECT 1,1,'bounded '||n FROM generate_series(1,103) n`)
	check(t, err)
	u, err := chat.Users.Find(ctx, db, 1)
	check(t, err)
	matches, err := u.SearchMessages(ctx, db, "bounded")
	if err != nil || len(matches) != 100 || matches[0].Body != "bounded 4" || matches[99].Body != "bounded 103" {
		t.Fatal(len(matches), err)
	}
	_, err = db.Exec(ctx, "DELETE FROM memberships WHERE room_id=1 AND user_id=1")
	check(t, err)
	revoked := b.request("/searches?q=hello", nil, nil)
	expect(t, revoked, 200, "")
	if strings.Contains(revoked.Body.String(), "<article") {
		t.Fatal("search exposed a former room")
	}
	expect(t, b.request("/searches/clear", url.Values{"_method": {"DELETE"}}, nil), 303, "/searches")
	remaining, err := chat.Searches.Sole(ctx, db)
	if err != nil || remaining.UserID != 2 {
		t.Fatal(remaining, err)
	}
}

func TestSearchDocumentUpgrade(t *testing.T) {
	ctx, db := t.Context(), database(t)
	installed(t, db)
	runner := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{os.DirFS("db/migrate")}}
	const version = 20261213172000
	check(t, runner.Down(ctx, version))
	const original = "“Plan ahead” — café—東京. example.org"
	_, err := db.Exec(ctx, "INSERT INTO messages(room_id,creator_id,body) VALUES(1,1,$1)", original)
	check(t, err)
	check(t, runner.Up(ctx, version))
	u := chat.User{ID: 1}
	for _, term := range []string{"plan ahead", "café 東京", "example.org"} {
		matches, err := u.SearchMessages(ctx, db, term)
		if err != nil || len(matches) != 1 || matches[0].Body != original {
			t.Fatalf("%q after upgrade: %v, %v", term, matches, err)
		}
	}
}

func TestSearchHistory(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	installed(t, db)
	user, err := chat.Users.Find(ctx, db, 1)
	check(t, err)
	done := make(chan error, 16)
	for i := 0; i < cap(done); i++ {
		go func() { _, err := user.RecordSearch(ctx, db, fmt.Sprintf("term %d", i)); done <- err }()
	}
	for range cap(done) {
		check(t, <-done)
	}
	history := chat.Users.Searches.For(user)
	if n, err := history.Count(ctx, db); err != nil || n != 10 {
		t.Fatal(n, err)
	}
	rows, err := user.RecentSearches().All(ctx, db)
	check(t, err)
	oldest := rows[len(rows)-1]
	_, err = user.RecordSearch(ctx, db, oldest.Query)
	check(t, err)
	_, err = user.RecordSearch(ctx, db, "café-東京")
	check(t, err)
	rows, err = user.RecentSearches().All(ctx, db)
	if err != nil || len(rows) != 10 || rows[0].Query != "café 東京" || rows[1].ID != oldest.ID {
		t.Fatal(rows, err)
	}
}

func TestSearchTrace(t *testing.T) {
	t.Parallel()
	type trace struct {
		Before, After, Remaining int64
		History                  []string
	}
	var got, want trace
	data, err := os.ReadFile("testdata/searches.json")
	check(t, err)
	check(t, json.Unmarshal(data, &want))
	ctx, db := t.Context(), database(t)
	b, _ := installed(t, db)
	_, err = db.Exec(ctx, "INSERT INTO messages(room_id,creator_id,body) VALUES (1,1,'Hickory and walnut')")
	check(t, err)
	clearHistory := func() {
		expect(t, b.request("/searches/clear", url.Values{"_method": {"DELETE"}}, nil), 303, "/searches")
	}
	hits := func() int64 {
		w := b.request("/searches?q=hickory+AND", nil, nil)
		expect(t, w, 200, "")
		return int64(strings.Count(w.Body.String(), "Hickory and walnut"))
	}
	clearHistory()
	got.Before = hits()
	for _, number := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 5} {
		term := fmt.Sprintf("term-%d", number)
		expect(t, b.request("/searches", url.Values{"q": {term}}, nil), 303, fmt.Sprintf("/searches?q=term+%d", number))
	}
	u, err := chat.Users.Find(ctx, db, 1)
	check(t, err)
	rows, err := u.RecentSearches().All(ctx, db)
	check(t, err)
	for _, row := range rows {
		got.History = append(got.History, row.Query)
	}
	clearHistory()
	got.Remaining, err = chat.Searches.Count(ctx, db)
	check(t, err)
	_, err = db.Exec(ctx, "DELETE FROM memberships WHERE user_id=1 AND room_id=1")
	check(t, err)
	got.After = hits()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestBlankSearchSkipsDatabase(t *testing.T) {
	t.Parallel()
	u := chat.User{ID: 1}
	rows, err := u.SearchMessages(t.Context(), nil, " ! ... ")
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	rows, err = u.MessagesPage(t.Context(), nil, 1, chat.Cursor{Search: "\x00 ... "})
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
