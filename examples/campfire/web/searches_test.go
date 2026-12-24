package web_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

// Both room and search cards carry the presentation ID. The fixture starts
// at 1, so a repeated card cannot stand in for a missing one. During a mixed
// burst the room snapshot may include neither, one or both concurrent posts.
func messageWindow(page *httptest.ResponseRecorder, count, first, latestFirst int) bool {
	body := bytes.TrimSpace(page.Body.Bytes())
	kind, _, _ := strings.Cut(page.Header().Get("Content-Type"), ";")
	if page.Code != 200 || kind != "text/html" ||
		!utf8.Valid(body) || !bytes.HasPrefix(body, []byte("<!doctype html>")) || !bytes.HasSuffix(body, []byte("</html>")) {
		return false
	}
	const marker = `id="presentation_message_`
	for range count {
		_, rest, ok := bytes.Cut(body, []byte(marker))
		if !ok {
			return false
		}
		raw, tail, ok := bytes.Cut(rest, []byte{'"'})
		id, err := strconv.Atoi(string(raw))
		if !ok || err != nil || id < first || id > latestFirst {
			return false
		}
		first, latestFirst = id+1, id+1
		body = tail
	}
	return !bytes.Contains(body, []byte(marker))
}

func TestBenchmarkMessageWindow(t *testing.T) {
	t.Parallel()
	const body = `<!doctype html><html><div id="presentation_message_2"></div><div id="presentation_message_3"></div></html>`
	check := func(input string, want bool) {
		t.Helper()
		page := httptest.NewRecorder()
		page.Header().Set("Content-Type", "text/html; charset=utf-8")
		testcases.WriteString(t, page, input)
		if messageWindow(page, 2, 1, 3) != want {
			t.Errorf("unexpected window in %q", input)
		}
	}
	check(body, true)
	check(strings.Replace(body, "_3", "_2", 1), false)
	check(strings.NewReplacer("_2", "_3", "_3", "_2").Replace(body), false)
	check(strings.Replace(body, "_2", "_1", 1), false)
	check(strings.Replace(body, "_2", "_4", 1), false)
	check(strings.TrimSuffix(body, "</html>"), false)
	check(strings.Replace(body, "</html>", `<div id="presentation_message_4"></div></html>`, 1), false)
}

func warmMessagePage(b *testing.B, client *webtest.Session, path string, count int) (*httptest.ResponseRecorder, string) {
	b.Helper()
	page := client.Get(path, 200)
	if !messageWindow(page, count, 1, 1) {
		b.Fatalf("invalid warmup page at %s", path)
	}
	return page, webtest.Token(b, page)
}

// Compare the same full page of plain messages through both authenticated
// HTTP paths. Keep the session and CSRF cookie between requests.
func BenchmarkMessagePages(b *testing.B) {
	benchmarkMessagePages(b, 1, 1)
}

func BenchmarkFullSearch(b *testing.B) {
	db, token, _ := twoReaders(b)
	app, _ := messagePageFixture(b, db, false, 1, 100)
	client := signedIn(b, app, token)
	const path = "/searches?q=Grailrender"
	warmMessagePage(b, client, path, 100)
	b.ReportAllocs()
	for b.Loop() {
		page := client.Get(path, 200)
		if !messageWindow(page, 100, 1, 1) {
			b.Fatal("invalid search window")
		}
		if n := bytes.Count(page.Body.Bytes(), []byte("Grailrender post ")); n != 100 {
			b.Fatalf("rendered %d messages", n)
		}
	}
}

// Each iteration is a burst of four requests, as in message_pages.rb.
// Compare the generated default with the web server's pool on the same WAL file.
func BenchmarkRichMessagePages(b *testing.B) {
	for _, connections := range []int{1, 4} {
		b.Run(fmt.Sprintf("connections=%d", connections), func(b *testing.B) {
			benchmarkMessagePages(b, 4, connections)
		})
	}
}

func messagePageFixture(b *testing.B, db *sql.DB, rich bool, connections, count int) (*web.Application, string) {
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(connections)
	db.SetMaxIdleConns(connections)
	ctx := b.Context()
	room, err := (chat.RoomChange{Type: chat.Closed, Name: "All Talk", Users: []int64{1, 2}}).Save(ctx, store, 1, 0)
	if err != nil {
		b.Fatal(err)
	}
	streams := web.LoadMessageStreams()
	for i := range count {
		draft := chat.Draft{Body: fmt.Sprintf("Grailrender post %d", i)}
		if rich {
			draft.Body = richPost(draft.Body)
		}
		if _, publishErr := draft.Publish(ctx, store, room.ID, 1, streams.Append); publishErr != nil {
			b.Fatal(publishErr)
		}
	}
	app, err := web.Routes(records)
	if err != nil {
		b.Fatal(err)
	}
	return app, fmt.Sprintf("/rooms/%d", room.ID)
}

func richPost(text string) string {
	return "<p>" + text + " <strong>ready</strong> &amp; <em>checked</em></p><ul><li>Ship</li><li>Verify</li></ul>"
}

func benchmarkMessagePages(b *testing.B, readers, connections int) {
	db, token, _ := twoReaders(b)
	app, room := messagePageFixture(b, db, readers > 1, connections, 40)
	for _, path := range []string{room, "/searches?q=Grailrender"} {
		b.Run(path, func(b *testing.B) {
			clients := make([]*webtest.Session, readers)
			for i := range clients {
				client := signedIn(b, app, token)
				warmMessagePage(b, client, path, 40)
				clients[i] = client
			}
			pages := make([]*httptest.ResponseRecorder, readers)
			b.ReportAllocs()
			for b.Loop() {
				var group sync.WaitGroup
				for i := 1; i < readers; i++ {
					group.Go(func() { pages[i] = clients[i].Get(path, 200) })
				}
				pages[0] = clients[0].Get(path, 200)
				group.Wait()
				for _, page := range pages {
					if !messageWindow(page, 40, 1, 1) {
						b.Fatal("invalid message window")
					}
					if n := bytes.Count(page.Body.Bytes(), []byte("Grailrender post ")); n != 40 {
						b.Fatalf("rendered %d messages", n)
					}
					if readers > 1 && bytes.Count(page.Body.Bytes(), []byte("<strong>ready</strong>")) != 40 {
						b.Fatal("missing rich text")
					}
				}
			}
			b.ReportMetric(float64(pages[0].Body.Len()), "bytes/page")
		})
	}
}

// Two members post concurrently while reading the latest room and a stable
// set of search hits. New posts change the room but never match the query.
func BenchmarkMixedMessagePages(b *testing.B) {
	for _, connections := range []int{1, 4} {
		b.Run(fmt.Sprintf("connections=%d", connections), func(b *testing.B) {
			db, first, second := twoReaders(b)
			app, room := messagePageFixture(b, db, true, connections, 40)
			const origin = "http://campfire.example"
			var cookies [4][]*http.Cookie
			var csrf [4]string
			for i, token := range []string{first, second, first, second} {
				session := requestCookie(string(controllers.SessionCookie), token)
				client := webtest.New(b, app, origin)
				client.SetCookie(session)
				page, formToken := warmMessagePage(b, client, room, 40)
				cookies[i] = append(page.Result().Cookies(), session)
				csrf[i] = formToken
			}
			var samples [4][]time.Duration
			var round int
			b.ReportAllocs()
			for b.Loop() {
				round++
				var requests [4]*http.Request
				requests[0] = httptest.NewRequestWithContext(b.Context(), "GET", origin+room, nil)
				requests[1] = httptest.NewRequestWithContext(b.Context(), "GET", origin+"/searches?q=Grailrender", nil)
				for i := 2; i < 4; i++ {
					id := fmt.Sprintf("mixed-%d-%d", round, i)
					fields := url.Values{"authenticity_token": {csrf[i]}, "message[body]": {richPost(id)}, "message[client_message_id]": {id}}
					r := webtest.Form(b, "POST", origin+room+"/messages", fields)
					r.Header.Set("Accept", "text/vnd.turbo-stream.html")
					requests[i] = r
				}
				var pages [4]*httptest.ResponseRecorder
				var group sync.WaitGroup
				start := time.Now()
				for i, r := range requests {
					group.Go(func() {
						for _, cookie := range cookies[i] {
							r.AddCookie(cookie)
						}
						pages[i] = httptest.NewRecorder()
						app.ServeHTTP(pages[i], r)
						samples[i] = append(samples[i], time.Since(start))
					})
				}
				group.Wait()
				if !messageWindow(pages[0], 40, 2*round-1, 2*round+1) || !messageWindow(pages[1], 40, 1, 1) {
					b.Fatalf("invalid room or search window in round %d", round)
				}
				for i, page := range pages {
					want := 40
					if i >= 2 {
						want = 1
					}
					if page.Code != 200 || bytes.Count(page.Body.Bytes(), []byte("<strong>ready</strong>")) != want {
						b.Fatalf("round %d request %d: status %d, expected %d rich posts", round, i, page.Code, want)
					}
				}
			}
			if n, err := chat.Messages.Count(b.Context(), sqlite.Wrap(db)); err != nil || n != int64(40+2*round) {
				b.Fatalf("stored %d messages after %d rounds: %v", n, round, err)
			}
			reportLatency(b, "room", samples[0])
			reportLatency(b, "search", samples[1])
			reportLatency(b, "post", append(samples[2], samples[3]...))
		})
	}
}

func reportLatency(b *testing.B, path string, elapsed []time.Duration) {
	slices.Sort(elapsed)
	for _, p := range []int{50, 95, 99} {
		b.ReportMetric(float64(elapsed[(len(elapsed)*p-1)/100].Microseconds()), fmt.Sprintf("us/%s-p%d", path, p))
	}
}

// Replay Campfire's PostgreSQL rich-text regression against the SQLite
// index and a second reader. See testdata/grail_search_test.rb for Once.
func TestRichMessageText(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	author := signedIn(t, app, token)
	const path = "/rooms/1/messages"
	const body = "<blockquote><p>Plan <b>ahead</b></p></blockquote><ol><li>Review<ul><li>Ship</li></ul></li></ol>"
	fields := url.Values{"authenticity_token": {author.GetToken("/rooms/1")}, "message[body]": {"<section>" + body + "</section>"}}
	author.Post(path, fields, 303)
	check := func(query, markup, text string) {
		t.Helper()
		posts, err := chat.SearchMessages(t.Context(), records, 2, query, "")
		if err != nil || len(posts) != 1 || posts[0].ID != 1 || string(posts[0].Body.HTML) != markup || posts[0].Body.Text != text {
			t.Fatalf("search %q: %+v, %v", query, posts, err)
		}
		var indexed string
		if err := db.QueryRowContext(t.Context(), "SELECT body FROM message_search_index WHERE rowid=1").Scan(&indexed); err != nil || indexed != text {
			t.Fatalf("indexed %q, want %q: %v", indexed, text, err)
		}
	}
	check("plan ship", body, "“Plan ahead”\n\n1. Review\n  • Ship")
	const caption = "<figure><figcaption>Delivered</figcaption></figure>"
	fields.Set("_method", "PATCH")
	fields.Set("message[body]", caption)
	author.Post(path+"/1", fields, 302)
	check("delivered", caption, "[Delivered]")
	if posts, err := chat.SearchMessages(t.Context(), records, 2, "plan ship", ""); err != nil || len(posts) != 0 {
		t.Fatalf("old words after edit: %+v, %v", posts, err)
	}
}

func TestDirectSearchCards(t *testing.T) {
	t.Parallel()
	db, first, second := twoReaders(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx := t.Context()
	room, err := (chat.RoomChange{Type: chat.Direct, Users: []int64{2}}).Save(ctx, store, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(ctx, "UPDATE users SET bio='Tools & support' WHERE id=1"); execErr != nil {
		t.Fatal(execErr)
	}
	live, err := (chat.Draft{Body: "Shared agenda"}).Publish(ctx, store, room.ID, 1, web.LoadMessageStreams().Append)
	if err != nil {
		t.Fatal(err)
	}
	const titleAttr = `title="Ada – Tools &amp; support"`
	if !bytes.Contains(live, []byte(titleAttr)) {
		t.Fatal("missing author bio in live message")
	}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	author, reader := signedIn(t, app, first), signedIn(t, app, second)
	check := func(client *webtest.Session, title, participants string) {
		t.Helper()
		roomPage := client.Get(fmt.Sprintf("/rooms/%d", room.ID), 200).Body.String()
		if !strings.Contains(roomPage, "<title>"+title+"</title>") {
			t.Fatalf("expected personalized room title %q", title)
		}
		page := client.Get("/searches?q=agenda", 200).Body.String()
		if !strings.Contains(page, titleAttr) {
			t.Fatal("missing author bio in search")
		}
		if !strings.Contains(page, "Shared agenda") || !strings.Contains(page, "</time><span>"+participants+"</span></a>") || strings.Contains(page, "Message options") {
			t.Fatalf("expected a read-only result naming %q", participants)
		}
	}
	const kevin = "&lt;em&gt;Kevin&lt;/em&gt;"
	check(author, kevin, "Ada and "+kevin)
	check(reader, "Ada", "Ada and "+kevin)
	check(author, kevin, "Ada and "+kevin)
	// Changing the other participant's name leaves the message untouched.
	if _, err := db.ExecContext(ctx, "UPDATE users SET name='Pat' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	check(author, "Pat", "Ada and Pat")
	check(reader, "Ada", "Ada and Pat")
}

func TestSearches(t *testing.T) {
	t.Parallel()
	db, _, token := twoReaders(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx := t.Context()
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, app, "http://campfire.example")
	reader.Get("/searches", 302)
	reader.SetSession(controllers.SessionCookie, token)
	for _, query := range []string{"%00", "hello%00world", "%FF", "%ZZ", "hello&extra=%FF"} {
		reader.Get("/searches?q="+query, 400)
	}
	page := reader.Get("/searches", 200)
	csrf := webtest.Token(t, page)
	streams := web.LoadMessageStreams()
	if _, err := (chat.Draft{Body: "Hello world!"}).Publish(ctx, store, 1, 1, streams.Append); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reader.Get("/searches?q=hello", 200).Body.String(), "Hello world!") {
		t.Fatal("missing reachable message")
	}
	for _, word := range []string{"", "AND", "OR", "NOT"} {
		if strings.Contains(reader.Get("/searches?q="+word, 200).Body.String(), `class="message"`) {
			t.Fatalf("unexpected results for %q", word)
		}
	}
	if _, err := (chat.Draft{Body: "Salt and pepper"}).Publish(ctx, store, 1, 1, streams.Append); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ raw, heading string }{
		{"salt—AND", "<h2><span>“salt AND”</span> 1</h2>"},
		{"!?", ""},
	} {
		body := reader.Get("/searches?q="+url.QueryEscape(test.raw), 200).Body.String()
		if !controllertest.HasTag(body, "input", "name", "q", "value", test.raw) ||
			strings.Contains(body, "<h2>") != (test.heading != "") || !strings.Contains(body, test.heading) {
			t.Errorf("wrong search field or heading for %q", test.raw)
		}
	}
	const query = "/searches?q=salt+AND"
	for _, path := range []string{"/rooms/1", "/rooms/1/messages"} {
		body := reader.Get(path+"?q=salt+AND", 200).Body.String()
		if !strings.Contains(body, "Hello world!") || !strings.Contains(body, "Salt and pepper") {
			t.Errorf("%s filtered the timeline by q", path)
		}
	}
	result := reader.Get(query, 200)
	if !strings.Contains(result.Body.String(), "Salt and pepper") || strings.Contains(result.Body.String(), "Hello world!") || result.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(result.Header(), result.Body.String())
	}
	// The same signed-in user can open these pages with a different
	// browser cookie jar. Neither page may replay the first jar's token.
	other := signedIn(t, app, token)
	for _, path := range []string{"/rooms/1", query} {
		first := reader.GetToken(path)
		second := other.GetToken(path)
		other.Post("/searches", url.Values{"authenticity_token": {first}, "q": {"salt"}}, 403)
		other.Post("/searches", url.Values{"authenticity_token": {second}, "q": {"a", "b"}}, 400)
	}
	if recent, err := accounts.RecentSearches(ctx, records, 2); err != nil || len(recent) != 0 {
		t.Fatal(recent, err)
	}
	reader.Post("/searches", url.Values{"q": {"salt"}}, 403)
	reader.Post("/searches", url.Values{"q": {"a", "b"}, "authenticity_token": {csrf}}, 400)
	save := reader.Post("/searches", url.Values{"q": {"salt—AND"}, "authenticity_token": {csrf}}, 302)
	if save.Header().Get("Location") != query {
		t.Fatal(save.Header())
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=2 AND room_id=1"); err != nil {
		t.Fatal(err)
	}
	staleRoom(t, reader, "/rooms/1")
	req := httptest.NewRequestWithContext(t.Context(), "GET", query, nil)
	req.Header.Set("If-None-Match", "*")
	fresh := reader.Do(req, 200)
	if strings.Contains(fresh.Body.String(), "Salt and pepper") || !strings.Contains(fresh.Body.String(), "Clear recent searches") {
		t.Fatal(fresh.Body.String())
	}
	reader.Post("/searches/clear", url.Values{"_method": {"DELETE"}, "authenticity_token": {webtest.Token(t, fresh)}}, 302)
	if recent, err := accounts.RecentSearches(ctx, records, 2); err != nil || len(recent) != 0 {
		t.Fatal(recent, err)
	}
}

// Replay the PostgreSQL TestListDocuments cases through the SQLite app.
// A saved query can contain punctuation even though new submissions normalize it.
func TestSearchDocuments(t *testing.T) {
	t.Parallel()
	db, _, token := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	reader := signedIn(t, app, token)
	empty := reader.Get("/searches", 200).Body.String()
	if strings.Contains(empty, "<h2>") || strings.Contains(empty, "<article") || strings.Contains(empty, "Clear recent searches") {
		t.Fatal("unexpected heading, hits or recent searches")
	}
	const term = `a ?&+#"</h2>`
	for _, query := range []string{"tea", term} {
		if err := accounts.RecordSearch(t.Context(), records, 2, query); err != nil {
			t.Fatal(err)
		}
	}
	path := "/searches?q=" + url.QueryEscape(term)
	const escaped = `a ?&amp;+#&quot;&lt;/h2&gt;`
	streams := web.LoadMessageStreams()
	published := 0
	for _, hits := range []int{0, 1, 40} {
		for ; published < hits; published++ {
			if _, err := (chat.Draft{Body: "a h2"}).Publish(t.Context(), events.Store{DB: records}, 1, 1, streams.Append); err != nil {
				t.Fatal(err)
			}
		}
		body := reader.Get(path, 200).Body.String()
		if strings.Count(body, "<article") != hits {
			t.Fatalf("expected %d search cards", hits)
		}
		for _, want := range []string{
			fmt.Sprintf("<h2><span>“a        h2 ”</span> %d</h2>", hits),
			`>“` + escaped + `”</a>`,
			`href="/searches?q=tea"`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("%d hits, missing %s", hits, want)
			}
		}
		if !controllertest.HasTag(body, "input", "name", "q", "value", term) || !controllertest.HasTag(body, "a", "href", path, "title", term) {
			t.Fatalf("%d hits, search field or recent link lost the query", hits)
		}
	}
}

func TestBrowserSearch(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, reader := twoReaders(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `UPDATE users SET bio='Tools & "support"' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	room, err := (chat.RoomChange{Type: chat.Closed, Name: "Private" + strings.Repeat(" planning", 14), Users: []int64{1, 2}}).Save(ctx, store, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	picker, err := (chat.UserSearch{RoomID: room.ID}).Suggestions(ctx, records, 1)
	if err != nil || len(picker.Users) != 2 {
		t.Fatal("expected both room members", err)
	}
	streams := web.LoadMessageStreams()
	for i := range 12 {
		body := fmt.Sprintf("Salt and pepper %d", i)
		for _, user := range picker.Users {
			if i == 6+int(user.ID) {
				body += ` <action-text-attachment sgid="` + user.Token + `"></action-text-attachment>`
			}
		}
		if _, err := (chat.Draft{Body: body}).Publish(ctx, store, room.ID, 1, streams.Append); err != nil {
			t.Fatal(err)
		}
	}
	// Toronto midnight falls one minute after the first post. The next
	// two intervals bracket Once's inclusive five-minute grouping rule.
	if _, err := db.ExecContext(ctx, `UPDATE messages SET created_at=(unixepoch('2030-01-02 04:59:00')+
 CASE id WHEN 1 THEN 0 WHEN 2 THEN 60 WHEN 3 THEN 360 ELSE 661+(id-4)*60 END)*1000000`); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "search", admin, reader, fmt.Sprint(room.ID))
}

func TestSearchLength(t *testing.T) {
	t.Parallel()
	db, _, token := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	reader := signedIn(t, app, token)
	csrf := reader.GetToken("/searches")
	// Once preserves the submitted term through the redirect and history.
	query := strings.Repeat("é", 512) + "x"
	path := "/searches?q=" + url.QueryEscape(query)
	if !controllertest.HasTag(reader.Get(path, 200).Body.String(), "input", "name", "q", "value", query) {
		t.Fatal("shared search lost the query")
	}
	save := reader.Post("/searches", url.Values{"q": {query}, "authenticity_token": {csrf}}, 302)
	if got := save.Header().Get("Location"); got != path {
		t.Fatal("redirect lost the query", got)
	}
	recent, err := accounts.RecentSearches(t.Context(), records, 2)
	if err != nil || len(recent) != 1 || recent[0].Query != query {
		t.Fatal("history lost the query", len(recent), err)
	}
}

func TestBlankSearchHistory(t *testing.T) {
	t.Parallel()
	db, _, token := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	reader := signedIn(t, app, token)
	csrf := reader.GetToken("/searches")
	// No blank term should need the full-text index.
	if _, execErr := db.ExecContext(t.Context(), "ALTER TABLE message_search_index RENAME TO hidden_index"); execErr != nil {
		t.Fatal(execErr)
	}
	for _, raw := range []string{"!!!", " ", "", "。。。"} {
		query := strings.Repeat(" ", len([]rune(raw)))
		save := reader.Post("/searches", url.Values{"q": {raw}, "authenticity_token": {csrf}}, 302)
		path := save.Header().Get("Location")
		if path != "/searches?q="+url.QueryEscape(query) {
			t.Fatalf("search %q redirected to %q", raw, path)
		}
		body := reader.Get(path, 200).Body.String()
		if !controllertest.HasTag(body, "input", "name", "q", "value", query) || strings.Contains(body, "<h2>") || strings.Contains(body, "<article") {
			t.Fatalf("wrong input, heading or hits for %q", raw)
		}
	}
	history, err := accounts.RecentSearches(t.Context(), records, 2)
	if err != nil || len(history) != 3 || history[0].Query != "   " || history[1].Query != "" || history[2].Query != " " {
		t.Fatalf("wrong history after repeating punctuation: %+v, %v", history, err)
	}
}
