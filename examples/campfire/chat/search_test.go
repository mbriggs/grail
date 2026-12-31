package chat

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestRecentSearches(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx := t.Context()
	record := func(user int64, q string) {
		t.Helper()
		if err := accounts.RecordSearch(ctx, records, user, SearchQuery(q)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(user int64, want ...string) {
		t.Helper()
		rows, err := accounts.RecentSearches(ctx, records, user)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, row := range rows {
			got = append(got, row.Query)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("user %d history %q, want %q", user, got, want)
		}
	}
	record(1, "one")
	record(1, "café—東京_2!")
	record(1, "!?!")
	check(1, "   ", "café 東京_2 ", "one")
	for _, q := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "one", "eleven", "eleven"} {
		record(2, q)
	}
	check(2, "eleven", "one", "ten", "nine", "eight", "seven", "six", "five", "four", "three")
	if err := accounts.ClearSearches(ctx, records, 1); err != nil {
		t.Fatal(err)
	}
	check(1)
	record(1, "mine")
	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER reject_deactivation BEFORE UPDATE OF status ON users
 BEGIN SELECT RAISE(ABORT,'try again'); END`); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Deactivate(ctx, store, 1, 2); err == nil {
		t.Fatal("expected rollback")
	}
	check(2, "eleven", "one", "ten", "nine", "eight", "seven", "six", "five", "four", "three")
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER reject_deactivation"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Deactivate(ctx, store, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := accounts.RecordSearch(ctx, records, 2, "late"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	check(2)
	check(1, "mine")
}

func attachmentSearch(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	counted, queries := testdb.SQLiteQueries(t, db)
	render := func(Post) ([]byte, error) { return []byte("ok"), nil }
	var calls [2]int64
	for i, caption := range []string{"", "Orbit"} {
		d := Draft{Body: caption, File: upload("moon.txt", []byte("original"))}
		if _, err := d.Publish(ctx, store, 1, 1, render); err != nil {
			t.Fatal(err)
		}
		ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: int64(i + 1)}
		if _, err := ref.Update(ctx, events.Store{DB: sqlite.Wrap(counted)}, Draft{File: upload("pixel.txt", []byte("replacement"))}, render); err != nil {
			t.Fatal(err)
		}
		calls[i] = queries()
	}
	// The rename trigger indexes the filename only when there is no caption.
	// Neither edit needs a second index write from the application.
	t.Logf("file replacement calls without and with a caption: %v", calls)
	if calls[0] != calls[1] {
		t.Error("caption presence changed the number of database calls")
	}
	check := searchCheck(t, db)
	check("moon")
	check("pixel", 1)
	check("orbit", 2)

	// A restored editor paragraph can be blank without being the empty
	// string. A real caption can also equal the previous filename.
	if _, err := db.ExecContext(t.Context(), "UPDATE messages SET body=CASE id WHEN 1 THEN '<div>&nbsp;</div>' ELSE 'pixel.txt' END"); err != nil {
		t.Fatal(err)
	}
	if err := ReindexMessages(ctx, records); err != nil {
		t.Fatal(err)
	}
	check("pixel", 1, 2)
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
	draft := Draft{File: upload("sun.txt", []byte("new"))}
	fail := func(Post) ([]byte, error) { return nil, errors.New("render") }
	if _, err := ref.Update(ctx, store, draft, fail); err == nil {
		t.Fatal("accepted failed file replacement")
	}
	check("sun")
	check("pixel", 1, 2)
	for i, caption := range []string{"<div>&nbsp;</div>", "pixel.txt"} {
		ref.ID = int64(i + 1)
		if _, err := ref.Update(ctx, store, draft, render); err != nil {
			t.Fatal(err)
		}
		if m, err := Messages.Find(ctx, records, ref.ID); err != nil || m.Body != caption {
			t.Fatalf("file edit changed caption to %q: %v", m.Body, err)
		}
	}
	check("sun", 1)
	check("pixel", 2)
}

func searchCheck(t *testing.T, db *sql.DB) func(string, ...int64) {
	return func(q string, want ...int64) {
		t.Helper()
		posts, err := SearchMessages(t.Context(), sqlite.Wrap(db), 2, q, "")
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, p := range posts {
			got = append(got, p.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("query %q got %v want %v", q, got, want)
		}
	}
}

func TestMessageSearch(t *testing.T) {
	t.Parallel()
	t.Run("file replacement", attachmentSearch)
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx := t.Context()
	db.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	render := func(Post) ([]byte, error) { return []byte("ok"), nil }
	publish := func(d Draft) {
		t.Helper()
		if _, err := d.Publish(ctx, store, 1, 1, render); err != nil {
			t.Fatal(err)
		}
	}
	check := searchCheck(t, db)
	publish(Draft{Body: "<strong>Salt and eels</strong> Say hi, NOT bye"})
	check("strong")
	check("salt AND", 1)
	check(`say "hi NOT`, 1)
	check("AND", 1)
	check("eel", 1)
	check("OR")
	check("NOT", 1)
	check("NEAR")
	check("?!")
	check("salt OR")
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
	fail := func(Post) ([]byte, error) { return nil, errors.New("render") }
	if _, err := ref.Update(ctx, store, Draft{Body: "sharks"}, fail); err == nil {
		t.Fatal("accepted failed edit")
	}
	check("eel", 1)
	check("shark")
	if _, err := ref.Update(ctx, store, Draft{Body: "sharks"}, render); err != nil {
		t.Fatal(err)
	}
	check("eel")
	check("NOT")
	check("shark", 1)
	publish(Draft{File: upload("moon.txt", []byte("secret"))})
	check("moon", 2)
	check("secret")
	// Once asserts no index queries when adding or deleting a boost.
	// Hide the table for both writes, including on a file-only post.
	exec("ALTER TABLE message_search_index RENAME TO hidden_index")
	reaction := func(Reaction) ([]byte, error) { return []byte("ok"), nil }
	for _, id := range []int64{1, 2} {
		target := BoostTarget{MessageID: id, Viewer: 2}
		boost, err := target.Add(ctx, store, "Nice", reaction)
		if err != nil {
			t.Fatal(err)
		}
		if err := target.Remove(ctx, store, boost.ID, reaction); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE hidden_index RENAME TO message_search_index")
	check("shark", 1)
	check("moon", 2)
	exec("UPDATE message_files SET filename='pixel.txt' WHERE message_id=2")
	check("moon")
	check("pixel", 2)
	if _, err := ref.Destroy(ctx, store, renderRemoval); err != nil {
		t.Fatal(err)
	}
	check("shark")
	exec(`INSERT INTO rooms(name,type,creator_id) VALUES('Private','Rooms::Closed',1);
 WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<101)
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 SELECT 1,1,'<b>needle</b>','public-'||n,n FROM seq;
 WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<1100)
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 SELECT 2,1,'pixel needle','private-'||n,n FROM seq`)
	if err := ReindexMessages(ctx, records); err != nil {
		t.Fatal(err)
	}
	check("pixel", 2)
	want := make([]int64, 100)
	for i := range want {
		want[i] = int64(i + 4)
	}
	check("needle", want...)
	exec("DELETE FROM memberships WHERE user_id=2")
	check("pixel")
	check("needle")
}

func TestSearchPlan(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	plan := func(query string, args ...any) string {
		t.Helper()
		plan := testdb.SQLitePlan(t, db, query, args...)
		t.Log(plan)
		return plan
	}
	query, args, err := lastRoomQuery(1, 2).BuildFirstFor(arel.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	exit := plan(query, args...)
	if strings.Contains(exit, "TEMP B-TREE") || strings.Count(exit, "SEARCH memberships USING COVERING INDEX") != 2 {
		t.Fatal("search exit must not sort or scan the membership list")
	}
	labels := testdb.SQLiteReadPlan(t, db, func(reader sqlite.DB) error {
		return attachmentLabels(t.Context(), sqlite.Wrap(reader), `{"1":["2","file:example","emoji:3"]}`, func(attachmentLabelsRow) error { return nil })
	})
	for _, index := range []string{"SEARCH m USING COVERING INDEX", "SEARCH a USING INTEGER PRIMARY KEY", "SEARCH f USING INDEX", "SEARCH e USING INTEGER PRIMARY KEY"} {
		if !strings.Contains(labels, index) {
			t.Fatalf("missing %q in attachment plan", index)
		}
	}
	search := testdb.SQLiteReadPlan(t, db, func(reader sqlite.DB) error {
		_, err := searchCards(t.Context(), sqlite.Wrap(reader), 1, "cat")
		return err
	})
	if !strings.Contains(search, "VIRTUAL TABLE INDEX") || !strings.Contains(search, "SEARCH m USING INTEGER PRIMARY KEY") {
		t.Fatal("expected an FTS scan with primary key lookups")
	}
	// Discard hits in rooms the viewer can't see, and all but 100, before reading files.
	member, file := strings.Index(search, "SEARCH a USING"), strings.Index(search, "SEARCH f USING")
	if member < 0 || file < member {
		t.Fatal("expected the membership check before the file lookup")
	}
}

func TestSearchRooms(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	list, err := (UserSearch{RoomID: 1, Query: "Grace"}).Suggestions(ctx, records, 1)
	if err != nil || len(list.Users) != 1 {
		t.Fatal(list, err)
	}
	var file string
	if _, publishErr := (Draft{File: upload("menu.txt", []byte("today"))}).Publish(ctx, events.Store{DB: records}, 1, 1, func(p Post) ([]byte, error) {
		file = p.FileID
		return []byte("posted"), nil
	}); publishErr != nil {
		t.Fatal(publishErr)
	}
	token := fileToken(t, db, file)
	// An archived body can carry the same valid tokens into a different room.
	tag := func(token string) string {
		return `<action-text-attachment sgid="` + token + `"></action-text-attachment>`
	}
	body := "lunch " + tag(list.Users[0].Token) + " " + tag(token) + " :wave:"
	if _, execErr := db.ExecContext(ctx, `INSERT INTO custom_emojis(name,image,content_type) VALUES('wave',x'01','image/png');
 WITH RECURSIVE n(i) AS (VALUES(2) UNION ALL SELECT i+1 FROM n WHERE i<20)
 INSERT INTO rooms(id,name,type,creator_id) SELECT i,'Other'||i,'Rooms::Closed',1 FROM n;
 INSERT INTO memberships(room_id,user_id) SELECT id,1 FROM rooms WHERE id>1`); execErr != nil {
		t.Fatal(execErr)
	}
	if _, execErr := db.ExecContext(ctx, `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 SELECT id,1,?,'copy'||id,id FROM rooms ORDER BY id`, body); execErr != nil {
		t.Fatal(execErr)
	}
	if reindexMessagesErr := ReindexMessages(ctx, records); reindexMessagesErr != nil {
		t.Fatal(reindexMessagesErr)
	}
	reader, take := testdb.SQLiteQueries(t, db)
	posts, err := searchPosts(ctx, sqlite.Wrap(reader), 1, "lunch", "")
	if err != nil || len(posts) != 20 {
		t.Fatal(len(posts), err)
	}
	for i, post := range posts {
		html := string(post.Body.HTML)
		if post.RoomID != int64(i+1) || strings.Contains(html, "Grace") != (i == 0) || strings.Contains(html, "menu.txt") != (i == 0) || !strings.Contains(html, "custom-emoji") {
			t.Fatal(post.RoomID, html)
		}
	}
	// One read each for matches, signing key, scoped labels, shortcodes and boosts.
	if reads := take(); reads != 5 {
		t.Fatalf("20 rooms needed %d reads, want 5", reads)
	}
}

func TestReindexBatches(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	users, err := (UserSearch{RoomID: 1, Query: "Grace"}).Suggestions(ctx, sqlite.Wrap(db), 1)
	if err != nil || len(users.Users) != 1 {
		t.Fatal(users, err)
	}
	tag := `<action-text-attachment sgid="` + users.Users[0].Token + `"></action-text-attachment>`
	if _, err := db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<201)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT i*2,1,1,'post '||i||' '||?,'copy'||i,i FROM n`, tag); err != nil {
		t.Fatal(err)
	}
	pool, queries := testdb.SQLiteQueries(t, db)
	if err := ReindexMessages(ctx, sqlite.Wrap(pool)); err != nil {
		t.Fatal(err)
	}
	count := queries()
	t.Logf("201 signed messages took %d statements", count)
	var matches int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM message_search_index
 WHERE body='post '||(rowid/2)||' @' AND rowid%2=0`).Scan(&matches); err != nil || matches != 201 {
		t.Fatalf("indexed %d messages, %v", matches, err)
	}
	// Three transactions with a page read, one signing key and one FTS write each.
	if count > 15 {
		t.Fatalf("201 messages took %d statements", count)
	}
}

func TestReindexRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	// Sparse keys distinguish a failing message ID from its batch position.
	bad := strings.Repeat("<div>", 110) + "private caption"
	_, err := db.ExecContext(t.Context(), `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<103)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT i*3,1,1,CASE i WHEN 102 THEN ? ELSE 'old' END,'copy'||i,i FROM n`, bad)
	if err != nil {
		t.Fatal(err)
	}
	err = ReindexMessages(ctx, records)
	if err == nil || !strings.Contains(err.Error(), "message 306") || strings.Contains(err.Error(), "private caption") {
		t.Errorf("expected the failing message ID without its body, got %v", err)
	}
	var count, last int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*),max(rowid) FROM message_search_index").Scan(&count, &last); err != nil || count != 100 || last != 300 {
		t.Fatal("wrong committed page", count, last, err)
	}
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}}
	render := func(Post) ([]byte, error) { return []byte("edit"), nil }
	for id, body := range map[int64]string{3: "newer", 306: "“Plan ahead” — café—東京. example.org"} {
		ref.ID = id
		if _, err := ref.Update(ctx, events.Store{DB: records}, Draft{Body: body}, render); err != nil {
			t.Fatal(err)
		}
	}
	if err := ReindexMessages(ctx, records); err != nil {
		t.Fatal(err)
	}
	check := searchCheck(t, db)
	check("newer", 3)
	for _, term := range []string{"plan ahead", "café 東京", "example.org"} {
		check(term, 306)
	}
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM message_search_index").Scan(&count); err != nil || count != 103 {
		t.Fatal("incomplete retry", count, err)
	}
}

func TestSearchHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(4)
	start := make(chan struct{})
	done := make(chan error, 16)
	for i := range cap(done) {
		go func() {
			<-start
			done <- accounts.RecordSearch(ctx, records, 1, fmt.Sprintf("term %d", i))
		}()
	}
	close(start)
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	queries := func() []string {
		t.Helper()
		rows, err := accounts.RecentSearches(ctx, records, 1)
		if err != nil || len(rows) != 10 {
			t.Fatal(len(rows), err)
		}
		var terms []string
		for _, row := range rows {
			terms = append(terms, row.Query)
		}
		return terms
	}
	first := queries()
	for _, term := range []string{first[9], SearchQuery("café-東京")} {
		if err := accounts.RecordSearch(ctx, records, 1, term); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := queries(), append([]string{"café 東京", first[9]}, first[:8]...); !slices.Equal(got, want) {
		t.Fatalf("history %q, want %q", got, want)
	}
}

// Imported messages get higher IDs than everything posted before them.
func TestSearchAfterImport(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(ctx, `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'lunch today','recent',5000);
 WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<150)
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) SELECT 1,1,'lunch '||i,'imported'||i,i FROM n`); err != nil {
		t.Fatal(err)
	}
	if err := ReindexMessages(ctx, records); err != nil {
		t.Fatal(err)
	}
	posts, err := SearchMessages(ctx, records, 1, "lunch", "")
	if err != nil || len(posts) != 100 {
		t.Fatal(len(posts), err)
	}
	if first, last := posts[0].Body.Text, posts[99].Body.Text; first != "lunch 52" || last != "lunch today" {
		t.Errorf("found %q to %q", first, last)
	}
}

func TestBlankSearchSkipsDatabase(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"", " ! ... ", "\x00 ... "} {
		if hits, err := SearchMessages(t.Context(), nil, 1, query, ""); err != nil || len(hits) != 0 {
			t.Fatalf("blank search %q returned %v, %v", query, hits, err)
		}
	}
}

func TestSearchFilteredMarkup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	render := func(Post) ([]byte, error) { return []byte("ok"), nil }
	// Removed nodes must not join words across newlines in a code block.
	const source = "<pre>alpha\n<!-- cut -->beta\n<script>hidden</script>gamma</pre>"
	const saved = "<pre>alpha\nbeta\ngamma</pre>"
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
	check := func(stage string) {
		t.Helper()
		hits, err := SearchMessages(ctx, records, 2, "beta", "")
		if err != nil || len(hits) != 1 || hits[0].ID != ref.ID || hits[0].Body.Text != "alpha\nbeta\ngamma" || string(hits[0].Body.HTML) != saved {
			t.Fatalf("%s: filtered search got %+v, %v", stage, hits, err)
		}
		if hits, err := SearchMessages(ctx, records, 2, "hidden", ""); err != nil || len(hits) != 0 {
			t.Fatalf("%s: removed text indexed: %v, %v", stage, hits, err)
		}
	}
	if _, err := (Draft{Body: source}).Publish(ctx, store, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	check("publish")
	if _, err := ref.Update(ctx, store, Draft{Body: saved}, render); err != nil {
		t.Fatal(err)
	}
	check("edit")
	if err := ReindexMessages(ctx, records); err != nil {
		t.Fatal(err)
	}
	check("rebuild")
}
