package web_test

import (
	"fmt"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// A read-only snapshot reads, enables and restores PRAGMA query_only.
const snapshotPragmas = 3

func TestRoomQueries(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	pool, queries := testdb.SQLiteQueries(t, db)
	app, err := web.Routes(sqlite.Wrap(pool))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	// Session, BEGIN, room, messages, boosts, emoji catalog, COMMIT.
	// A deleted anchor needs one extra read for the latest messages.
	check := func(path string, first, last int, statements int64) {
		t.Helper()
		for pass := range 2 {
			queries()
			page := client.Get(path, 200).Body.String()
			if got := queries(); got != statements+snapshotPragmas {
				t.Errorf("%s posts %d–%d, pass %d used %d statements, want %d", path, first, last, pass, got, statements+snapshotPragmas)
			}
			cards := strings.Split(page, `<article class="message" id="message_`)[1:]
			if len(cards) != last-first+1 {
				t.Fatalf("%s: got %d cards, want posts %d–%d", path, len(cards), first, last)
			}
			for i, card := range cards {
				id := first + i
				if !strings.HasPrefix(card, fmt.Sprintf(`%d"`, id)) || strings.Count(card, `id="boost_`) != 1 ||
					strings.Count(card, fmt.Sprintf(`alt=":item%d:"`, id)) != 2 {
					t.Fatalf("%s: expected post %d and its boost with matching emoji", path, id)
				}
			}
		}
	}
	for n := 1; n <= 83; n++ {
		// Alternate creators and boosters. Each pair uses a different
		// shortcode so caching a single emoji cannot hide extra reads.
		code := fmt.Sprintf("item%d", n)
		if _, err := db.ExecContext(t.Context(), "INSERT INTO custom_emojis(name,image,content_type) VALUES(?,X'01','image/png')", code); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at) VALUES(?,1,?,?,?,?)",
			n, 1+n%2, "Hello :"+code+":", code, n); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "INSERT INTO boosts(message_id,booster_id,content,created_at) VALUES(?,?,?,?)", n, 2-n%2, ":"+code+":", n); err != nil {
			t.Fatal(err)
		}
		switch n {
		case 1, 20, 40, 41:
			check("/rooms/1", max(1, n-39), n, 7)
		}
	}
	check("/rooms/1/@42", 2, 82, 7)
	if _, err := db.ExecContext(t.Context(), "DELETE FROM messages WHERE id=42"); err != nil {
		t.Fatal(err)
	}
	check("/rooms/1/@42", 44, 83, 8)
}

func TestTimelineAccess(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	pool, take := testdb.SQLiteQueries(t, db)
	app, err := web.Routes(sqlite.Wrap(pool))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/rooms/1/messages"
	// Session, BEGIN, authorized messages, all boosts, COMMIT. A denied
	// page checks membership instead of loading boosts and rolls back.
	get := func(target, tag string, status int, calls int64) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "GET", target, nil)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		take()
		w := client.Do(req, status)
		if n := take(); n != calls+snapshotPragmas {
			t.Errorf("%s (%d) used %d calls, want %d", target, status, n, calls+snapshotPragmas)
		}
		return w
	}
	check := func(messages, boosts int) string {
		t.Helper()
		page := get(path, "", 200, 5)
		body := page.Body.String()
		if strings.Count(body, `<article class="message"`) != messages || strings.Count(body, `id="boost_`) != boosts {
			t.Fatalf("expected %d messages and %d boosts", messages, boosts)
		}
		tag := page.Header().Get("ETag")
		if tag == "" || get(path, tag, 304, 5).Header().Get("ETag") != tag {
			t.Fatal("missing or unstable history validator")
		}
		get(path+"/1", "", 200, 5)
		// The editor reads only the authorized source and skips boosts.
		get(path+"/1/edit", "", 200, 4)
		return tag
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'private message','first',1)"); err != nil {
		t.Fatal(err)
	}
	check(1, 0)
	if _, err := db.ExecContext(t.Context(), `WITH RECURSIVE n(i) AS (VALUES(2) UNION ALL SELECT i+1 FROM n WHERE i<40)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT i,1,1,'private message','post-'||i,i FROM n;
 INSERT INTO boosts(message_id,booster_id,content,created_at) SELECT id,2,'Nice',1 FROM messages`); err != nil {
		t.Fatal(err)
	}
	tag := check(40, 40)
	get(path+"?around=101,100,3", "", 200, 5)
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE room_id=1 AND user_id=1"); err != nil {
		t.Fatal(err)
	}
	denied := get(path, tag, 404, 5)
	get(path+"?around=101,100,3", tag, 404, 5)
	get(path+"/1/edit", "", 404, 4)
	if denied.Header().Get("ETag") != "" || strings.Contains(denied.Body.String(), "private message") {
		t.Fatal("revoked viewer received message data")
	}
}

func TestMessageHistory(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SetUp(t.Context(), records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/rooms/1/messages"
	client.Get(path, 204)
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	// Each adjacent pair shares a timestamp. Insert pairs in reverse time order.
	exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<84)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT i,1,1,'body','same', (i-1)/2 FROM n ORDER BY i DESC`)
	ids := regexp.MustCompile(`<article class="message" id="message_([0-9]+)"`)
	pages := map[string]string{}
	check := func(query string, start int) string {
		t.Helper()
		page := client.Get(path+query, 200)
		html := page.Body.String()
		found := ids.FindAllStringSubmatch(html, -1)
		if len(found) != 40 || strings.Contains(html, "<main>") || strings.Contains(html, "authenticity_token") {
			t.Fatalf("%s: expected 40 standalone messages, got %d", query, len(found))
		}
		for i, id := range found {
			if id[1] != fmt.Sprint(start+i) {
				t.Fatalf("%s: got %s at %d", query, id[1], i)
			}
		}
		tag := page.Header().Get("ETag")
		if tag == "" || page.Header().Get("Cache-Control") != "private, no-cache" {
			t.Fatal(page.Header())
		}
		if prior, ok := pages[tag]; ok && prior != html {
			t.Fatalf("%s reused a timeline validator for different content", query)
		}
		pages[tag] = html
		return tag
	}
	for _, tc := range []struct{ anchor, start, end int }{
		{1, 1, 41}, {42, 2, 82}, {84, 44, 84}, {85, 45, 84},
	} {
		for _, url := range []string{fmt.Sprintf("/rooms/1/@%d", tc.anchor), fmt.Sprintf("%s?around=%d", path, tc.anchor)} {
			body := client.Get(url, 200).Body.String()
			if strings.Contains(url, "/@") && !strings.Contains(body, `data-page-size="40"`) {
				t.Fatalf("%s: room missing reconnect page size", url)
			}
			found := ids.FindAllStringSubmatch(body, -1)
			if len(found) != tc.end-tc.start+1 {
				t.Fatalf("%s: got %d posts", url, len(found))
			}
			for i, m := range found {
				if m[1] != fmt.Sprint(tc.start+i) {
					t.Fatalf("%s at %d: %s", url, i, m[1])
				}
			}
		}
	}
	// Ignore missing candidates and honor reading order over numeric ID.
	exec(`INSERT INTO rooms(name,creator_id,type) VALUES('Other',1,'Rooms::Closed');
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at) VALUES(99,2,1,'foreign','other',1)`)
	if got := client.Get(path+"?around=100,99,42,1", 200).Body.String(); got != client.Get(path+"?around=42", 200).Body.String() {
		t.Fatal("history did not use the first surviving candidate")
	}
	check("?around=100,101", 45)
	if last := client.Get(path+"?around="+strings.Repeat("100,", 39)+"42", 200); last.Body.String() != client.Get(path+"?around=42", 200).Body.String() {
		t.Fatal("history skipped the last candidate on a full page")
	}
	tag := check("", 45)
	check("?before=44", 4)
	check("?after=41", 42)
	client.Get(path+"?before=1", 204)
	client.Get(path+"?after=84", 204)
	client.Get(path+"?before=100", 404)
	client.Get(path+"?before=%ZZ", 400)
	for _, q := range []string{"?around=42&around=1", "?around=1,,2", "?around=1,-2", "?around=" + strings.Repeat("1,", 40) + "2", "?around=42&before=1", "?around=1&after=2", "?around=0", "?before=-1", "?before=1&before=2", "?after=3&before=4"} {
		client.Get(path+q, 400)
	}
	conditional := func(want int) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Header.Set("If-None-Match", tag)
		return client.Do(r, want).Body.String()
	}
	conditional(304)
	// Edit across the page boundary in a different order from creation.
	for _, id := range []int{84, 44, 45} {
		exec(fmt.Sprintf("UPDATE messages SET body='See https://example.org/edited/%d' WHERE id=%d", id, id))
	}
	if body := conditional(200); !strings.Contains(body, `href="https://example.org/edited/84"`) || !strings.Contains(body, `href="https://example.org/edited/45"`) || strings.Contains(body, "edited/44") {
		t.Fatal("foreign edit did not replace the cached presentation")
	}
	tag = check("", 45)
	conditional(304)
	exec("UPDATE users SET name='Changed'")
	conditional(200)
	exec("DELETE FROM memberships")
	staleRoom(t, client, "/rooms/1/@42")
	client.Get(path+"?around=42", 404)
	conditional(404)
}

func TestCachedShortcode(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const literal = "campfire-csrf-literal authenticity_token csrf-token"
	if _, err := db.ExecContext(t.Context(), `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
		VALUES(1,1,?,'wave',1)`, literal+" :wave:"); err != nil {
		t.Fatal(err)
	}
	const path = "/rooms/1/messages"
	first := client.Get(path, 200)
	tag := first.Header().Get("ETag")
	if tag == "" || !strings.Contains(first.Body.String(), literal+" :wave:") {
		t.Fatal("missing validator or literal shortcode")
	}
	revalidate := func(status int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		req.Header.Set("If-None-Match", tag)
		req.Header.Set("Accept-Encoding", "gzip")
		page := client.Do(req, status)
		if page.Header().Get("Content-Encoding") != "" || page.Header().Get("Content-Security-Policy") != first.Header().Get("Content-Security-Policy") {
			t.Fatal("identity response or page policy changed")
		}
		return page.Body.String()
	}
	revalidate(304)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO custom_emojis(name,image,content_type) VALUES('wave',x'01','image/png')`); err != nil {
		t.Fatal(err)
	}
	if body := revalidate(200); !strings.Contains(body, literal) || !strings.Contains(body, `alt=":wave:"`) {
		t.Fatal(body)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM custom_emojis"); err != nil {
		t.Fatal(err)
	}
	revalidate(304)
}

func TestMessageCards(t *testing.T) {
	t.Parallel()
	db, first, second := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	author, reader := signedIn(t, app, first), signedIn(t, app, second)
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'Cached','a',1);
	INSERT INTO boosts(message_id,booster_id,content,created_at) VALUES(1,2,'Hi',1)`)
	cardKey := func(viewer int64) string {
		t.Helper()
		posts, err := (chat.History{Room: 1, Viewer: viewer}).Page(t.Context(), records)
		if err != nil || len(posts) != 1 || posts[0].PresentationKey() == "" {
			t.Fatal("missing shared card", err)
		}
		return posts[0].PresentationKey()
	}
	key := cardKey(1)
	page := author.Get("/rooms/1", 200).Body.String()
	if !strings.Contains(page, `data-viewer="1"`) || !strings.Contains(page, `id="boost_1"`) {
		t.Fatal("missing author or boost")
	}
	exec("UPDATE rooms SET name='Unrelated' WHERE id=2")
	if cardKey(2) != key {
		t.Fatal("unrelated room or different viewer invalidated the message card")
	}
	page = reader.Get("/rooms/1", 200).Body.String()
	if !strings.Contains(page, `data-viewer="2"`) || strings.Contains(page, `data-viewer="1"`) || !strings.Contains(page, `id="boost_1"`) {
		t.Fatal("wrong viewer or missing boost")
	}
	const path = "/rooms/1/messages"
	history := author.Get(path, 200)
	card := strings.TrimSpace(history.Body.String())
	single := reader.Get(path+"/1", 200).Body.String()
	if !strings.Contains(card, "Cached") || strings.Count(single, "<article") != 1 || !strings.Contains(single, card) {
		t.Fatal("standalone message did not reuse the history card")
	}
	tag := history.Header().Get("ETag")
	if tag == "" {
		t.Fatal("missing timeline validator")
	}
	conditional := func(status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		req.Header.Set("If-None-Match", tag)
		return reader.Do(req, status)
	}
	// The shared list has no viewer-specific controls or form tokens.
	if res := conditional(304); res.Body.Len() != 0 || res.Header().Get("ETag") != tag {
		t.Fatal("unchanged card was not reusable")
	}
	check := func(want, absent string) {
		t.Helper()
		res := conditional(200)
		page := res.Body.String()
		fresh := res.Header().Get("ETag")
		if fresh == "" || fresh == tag || !strings.Contains(page, want) || strings.Contains(page, absent) {
			t.Fatalf("want new validator and %q without %q in %s", want, absent, page)
		}
		tag = fresh
	}
	exec("UPDATE users SET bio='Tools & <support>' WHERE id=1")
	check(`title="Ada – Tools &amp; &lt;support&gt;"`, "Tools & <support>")
	exec("UPDATE users SET bio='  ' WHERE id=1")
	check(`title="Ada"`, "Ada –")
	exec("UPDATE users SET name='Edited' WHERE id=2")
	check("Edited boosted Hi", "Kevin")
	exec("UPDATE users SET bio='On call' WHERE id=2")
	check(`title="Edited – On call"`, "Kevin")
	exec("UPDATE boosts SET content='Bye' WHERE id=1")
	check("Edited boosted Bye", "boosted Hi")
	exec("DELETE FROM boosts")
	check("Cached", `id="boost_1"`)
	exec("DELETE FROM memberships WHERE room_id=1 AND user_id=2")
	for _, res := range []*httptest.ResponseRecorder{conditional(404), reader.Get(path, 404)} {
		if res.Header().Get("ETag") != "" || strings.Contains(res.Body.String(), "Cached") {
			t.Fatal("revoked viewer received a cached article or validator")
		}
	}
	author.Get(path, 200)
}

// A WAL reader keeps its snapshot across a foreign commit. The next
// request must see the edit even if the old card is warm.
func TestMessageSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(2)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const posted = 1797539900123456
	if _, execErr := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'Earlier','a',?)", posted); execErr != nil {
		t.Fatal(execErr)
	}
	const path = "/rooms/1/messages"
	if page := client.Get(path, 200).Body.String(); !strings.Contains(page, "Earlier") {
		t.Fatal("missing original card")
	}
	old, err := sqlite.Snapshot(ctx, records, func(snapshot record.DB) (chat.Message, error) {
		first, findErr := chat.Messages.Find(ctx, snapshot, 1)
		if findErr != nil {
			return chat.Message{}, findErr
		}
		first.Body = "Request-local"
		if original, ok := chat.Messages.Original(first); !ok || original.Body != "Earlier" || !chat.Messages.Diff(&original, &first).Any() {
			t.Fatal("local edit changed the persisted revision")
		}
		if _, opErr := db.ExecContext(ctx, "UPDATE messages SET body='Later' WHERE id=1"); opErr != nil {
			return chat.Message{}, opErr
		}
		return chat.Messages.Find(ctx, snapshot, first.ID)
	})
	if err != nil || old.Body != "Earlier" || old.CreatedAt != posted {
		t.Fatal("snapshot", old.Body, old.CreatedAt, err)
	}
	original, ok := chat.Messages.Original(old)
	if !ok || chat.Messages.Diff(&original, &old).Any() {
		t.Fatal("lost persisted revision")
	}
	fresh, err := chat.Messages.Find(ctx, records, 1)
	if err != nil || fresh.Body != "Later" || fresh.CreatedAt != posted {
		t.Fatal("fresh read", fresh.Body, fresh.CreatedAt, err)
	}
	page := client.Get(path, 200).Body.String()
	if !strings.Contains(page, "Later") || strings.Contains(page, "Earlier") {
		t.Fatal("stale response")
	}
}

// The last history read fails after the controller stages last_room.
// A failed render must publish neither the cookie nor the private article.
func TestRoomPublication(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	if _, err := db.ExecContext(t.Context(), "UPDATE rooms SET name=? WHERE id=1", "R&D </title><em>Planning</em>"); err != nil {
		t.Fatal(err)
	}
	pool, take := testdb.SQLiteQueries(t, db)
	app, err := web.Routes(sqlite.Wrap(pool))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 VALUES(1,1,'private article','a',1)`); err != nil {
		t.Fatal(err)
	}
	check := func(status int, want bool, accept string) {
		t.Helper()
		take()
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/rooms/1", nil)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		response := signedIn(t, app, token).Do(req, status)
		if status == 500 && strings.Contains(response.Body.String(), "<title>Something went wrong (500)</title>") != (accept == "text/html") {
			t.Errorf("wrong error page for Accept %q", accept)
		}
		const title = "<title>R&amp;D &lt;/title&gt;&lt;em&gt;Planning&lt;/em&gt;</title>"
		if strings.Contains(response.Body.String(), title) != want {
			t.Errorf("status %d, expected escaped room title visible=%t", status, want)
		}
		if n := take(); n != 6+snapshotPragmas {
			t.Errorf("room (%d) used %d calls, want 9", status, n)
		}
		var visit string
		for _, cookie := range response.Result().Cookies() {
			if cookie.Name == "last_room" {
				visit = cookie.Value
			}
		}
		if strings.Contains(response.Body.String(), "private article") != want || (want && visit != "1") || (!want && visit != "") {
			t.Fatalf("status %d, last_room %q, unexpected article visibility", status, visit)
		}
	}
	check(200, true, "")
	if _, err := db.ExecContext(t.Context(), "ALTER TABLE boosts RENAME TO offline_boosts"); err != nil {
		t.Fatal(err)
	}
	check(500, false, "")
	check(500, false, "text/html")
}
