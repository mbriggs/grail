package chat

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/testdb"
)

func TestInlineLabels(t *testing.T) {
	const label = "Kim & 'Max' <\"Lee\">"
	const escaped = "Kim &amp; &#39;Max&#39; &lt;&#34;Lee&#34;&gt;"
	file, err := (attachments{}).displayAttachment(richtext.Inline{ID: "file:7", Label: label})
	if err != nil {
		t.Fatal(err)
	}
	var boost Reaction
	boost.setText(label)
	if boost.Body.Text != label || boost.Body.HTML != escaped {
		t.Fatal(boost.Body)
	}
	for _, tc := range []struct {
		markup string
		copies int
	}{
		{string(file), 1},
		{string(emojiAttachment("7", label)), 3},
		{string(mention("7", label, inlineImage{src: "/avatar", title: label}, true)), 3},
	} {
		if strings.Count(tc.markup, escaped) != tc.copies || strings.Contains(tc.markup, label) {
			t.Fatal(tc.markup)
		}
	}
}

func TestSuggestionCasefold(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, query string }{
		{"ИГОРЬ ÉMILE ΩMEGA", "игорь émile ωmega"},
		{"Straße", "strasse"},
		{"Straße", "st%S_e"},
		{"AdaX100Y", "Ada_100%"},
		{"Ada界100Y", "Ada_100%"},
		{"A\nB", "a_b"},
		{"A\xffB", "a\uFFFDb"},
	} {
		if _, err := db.ExecContext(ctx, "UPDATE users SET name=? WHERE id=1", tc.name); err != nil {
			t.Fatal(err)
		}
		page, err := (UserSearch{Query: tc.query}).Suggestions(ctx, records, 1)
		if err != nil || len(page.Users) != 1 || page.Users[0].ID != 1 {
			t.Errorf("search for %q in %q returned %d users, %v", tc.query, tc.name, len(page.Users), err)
		} else if got := page.Users[0].Name; got != string([]rune(tc.name)) {
			t.Errorf("suggestion for %q returned %q", tc.name, got)
		}
	}
}

func TestDirectoryFilter(t *testing.T) {
	db := testdb.SQLite(t)
	// Compare already-folded inputs to the same LIKE expression Rails uses.
	terms := []string{"", "%", "_", "a", "界", ".", "+", "[", "(", "\\", "\n"}
	for _, left := range terms {
		for _, right := range terms {
			term := left + right
			matches, err := directoryFilter(term)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"", "a", "a界", "aa", "a\n界", "界[", ".+(\\", "word" + term + "end"} {
				var want bool
				if err := db.QueryRowContext(t.Context(), "SELECT ? LIKE ?", name, "%"+term+"%").Scan(&want); err != nil {
					t.Fatal(err)
				}
				if matches(name) != want {
					t.Fatalf("name %q, term %q: SQLite matched=%t", name, term, want)
				}
			}
		}
	}
}

func TestRoomMentions(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(name,email_address,password_digest) VALUES('Давид','d@example.org','d'),('Guest','g@example.org','g');
 INSERT INTO memberships(room_id,user_id) VALUES(1,2);
 INSERT INTO rooms(name,type,creator_id) VALUES('Closed','Rooms::Closed',1);
 INSERT INTO memberships(room_id,user_id) VALUES(2,1)`)
	if _, err := (UserSearch{RoomID: 1}).Suggestions(ctx, records, 3); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("nonmember lookup", err)
	}
	list, err := (UserSearch{RoomID: 1, Query: "дав"}).Suggestions(ctx, records, 1)
	if err != nil || len(list.Users) != 1 || list.Users[0].Name != "Давид" {
		t.Fatalf("suggestions: %v %v", list, err)
	}
	token := list.Users[0].Token
	tag := `<action-text-attachment sgid="` + token + `" content="fake"><b>impostor</b></action-text-attachment>`
	render := func(p Post) ([]byte, error) { return []byte(p.Body.HTML), nil }
	tampered := strings.Replace(tag, token, token+"x", 1)
	missing := `<action-text-attachment>impostor</action-text-attachment>`
	for _, source := range []string{tampered, missing, `<action-text-attachment sgid="room.invalid"></action-text-attachment>`} {
		bodies, messageBodiesErr := messageBodies(ctx, records, 1, []string{source}, "")
		if messageBodiesErr != nil || len(bodies) != 1 || string(bodies[0].content.HTML) != "@someone" {
			t.Fatal("unverified attachment", bodies, messageBodiesErr)
		}
	}
	for _, bad := range []struct {
		body string
		room int64
	}{{room: 2, body: tag}, {room: 1, body: tampered}, {room: 1, body: missing}} {
		if _, publishErr := (Draft{Body: "Hello " + bad.body, ClientMessageID: "bad"}).Publish(ctx, store, bad.room, 1, render); !errors.Is(publishErr, ErrBody) {
			t.Fatal("invalid reference", publishErr)
		}
	}
	if ok, existsErr := Messages.Exists(ctx, records); existsErr != nil || ok {
		t.Fatal("rejected post persisted", existsErr)
	}
	live, err := (Draft{Body: "Hello " + tag, ClientMessageID: "ok"}).Publish(ctx, store, 1, 1, render)
	if err != nil || string(live) != `Hello <span class="mention" data-mention="2"><a href="/users/2" title="Давид" aria-label="Profile of Давид"><img src="`+list.Users[0].Avatar+`" alt="" width="18" height="18"></a>Давид</span>` {
		t.Fatal(string(live), err)
	}
	m, err := Messages.Find(ctx, records, 1)
	if err != nil || m.Body != `Hello <action-text-attachment sgid="`+token+`"></action-text-attachment>` {
		t.Fatal("stored presentation", m.Body, err)
	}
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
	checkSearch := func() {
		t.Helper()
		for _, query := range []string{"Давид", "New", "sgid", "impostor"} {
			if hits, searchMessagesErr := SearchMessages(ctx, records, 1, query, ""); searchMessagesErr != nil || len(hits) != 0 {
				t.Fatal(query, hits, searchMessagesErr)
			}
		}
	}
	checkSearch()
	// Trix saved a generic content type. Rebuild it from the visible
	// account before handing the attachment to Lexxy.
	exec(`UPDATE messages SET body=replace(body,'<action-text-attachment ', '<action-text-attachment content-type="application/octet-stream" ') WHERE id=1`)
	exec("UPDATE users SET name='<em>New</em>',bio='On call' WHERE id=2")
	detail, err := ref.displayAndEditor(ctx, db)
	if err != nil || !strings.Contains(detail.Editor, token) || !strings.Contains(string(detail.Post.Body.HTML), "&lt;em&gt;New&lt;/em&gt;") {
		t.Fatal("renamed", detail, err)
	}
	if !strings.Contains(string(detail.Post.Body.HTML), " – On call") || strings.Contains(detail.Editor, "On call") || strings.Contains(detail.Post.Body.Text, "On call") {
		t.Fatal("expected bio only on display link", detail)
	}
	if !strings.Contains(detail.Editor, `content-type="application/vnd.campfire.mention"`) || strings.Contains(detail.Editor, "octet-stream") {
		t.Fatal(detail.Editor)
	}
	exec("UPDATE users SET status='banned' WHERE id=2")
	list, err = (UserSearch{RoomID: 1}).Suggestions(ctx, records, 1)
	if err != nil || len(list.Users) != 1 || list.Users[0].Name != "Ada" {
		t.Fatal("inactive or outsider offered", list, err)
	}
	history, err := (History{Viewer: 1, Room: 1}).Page(ctx, records)
	if err != nil || len(history) != 1 || string(history[0].Body.HTML) != "Hello @someone" {
		t.Fatal("banned", history, err)
	}
	exec("UPDATE users SET status='active' WHERE id=2; DELETE FROM memberships WHERE user_id=2")
	detail, err = ref.displayAndEditor(ctx, db)
	if err != nil || detail.Editor != "Hello @someone" {
		t.Fatal("revoked", detail, err)
	}
	if err := ReindexMessages(ctx, records); err != nil {
		t.Fatal(err)
	}
	checkSearch()
	if hits, err := SearchMessages(ctx, records, 1, "hello", ""); err != nil || len(hits) != 1 || hits[0].Body.Text != "Hello @someone" {
		t.Fatal(hits, err)
	}
	if _, err := ref.Update(ctx, store, Draft{Body: "replay " + tag}, render); !errors.Is(err, ErrBody) {
		t.Fatal("stale edit", err)
	}
}

func TestEmojiAttachments(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO custom_emojis(name,image,content_type) VALUES ('campfire',x'01','image/png'),('basecamp',x'02','image/png'),('a_b',x'03','image/png');
 WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<20)
 INSERT INTO custom_emojis(name,image,content_type) SELECT 'wave'||i,x'04','image/png' FROM n`)
	for query, count := range map[string]int{"": 20, " \u00a0": 20, " camp": 0, "_": 1, "%": 0} {
		list, err := EmojiSuggestions(ctx, records, query)
		if err != nil || len(list) != count {
			t.Fatal(query, len(list), err)
		}
	}
	list, err := EmojiSuggestions(ctx, records, "CAMP")
	if err != nil || len(list) != 2 || list[0].Name != "campfire" || list[1].Name != "basecamp" {
		t.Fatal(list, err)
	}
	tag := func(token string) string {
		return `<action-text-attachment sgid="` + token + `" content-type="application/vnd.campfire.mention" content="impostor"></action-text-attachment>`
	}
	matches, err := (UserSearch{RoomID: 1, Query: "Ada"}).Suggestions(ctx, records, 1)
	if err != nil || len(matches.Users) != 1 {
		t.Fatal(matches, err)
	}
	input := tag(matches.Users[0].Token) + " " + tag(list[0].Token)
	code, err := messageBodies(ctx, records, 1, []string{"<code>" + input + "</code>"}, "")
	if err != nil || code[0].content.HTML != "<code>Ada :campfire:</code>" {
		t.Fatal(code, err)
	}
	render := func(p Post) ([]byte, error) { return []byte(p.Body.Text), nil }
	for _, forged := range []string{"emoji." + matches.Users[0].Token, strings.TrimPrefix(list[0].Token, "emoji.")} {
		if _, publishErr := (Draft{Body: tag(forged), ClientMessageID: "forged"}).Publish(ctx, store, 1, 1, render); !errors.Is(publishErr, ErrBody) {
			t.Fatal("swapped attachment type", publishErr)
		}
	}
	live, err := (Draft{Body: input, ClientMessageID: "mixed"}).Publish(ctx, store, 1, 1, render)
	if err != nil || string(live) != "Ada :campfire:" {
		t.Fatal(string(live), err)
	}
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
	detail, err := ref.displayAndEditor(ctx, db)
	if err != nil || !strings.Contains(detail.Editor, "application/vnd.campfire.custom-emoji") || strings.Contains(detail.Editor, "impostor") || !strings.Contains(string(detail.Post.Body.HTML), `src="/account/custom_emojis/1"`) {
		t.Fatal(detail, err)
	}
	exec(`DELETE FROM custom_emojis WHERE id=1; INSERT INTO custom_emojis(name,image,content_type) VALUES('campfire',x'05','image/png')`)
	detail, err = ref.displayAndEditor(ctx, db)
	markup := string(detail.Post.Body.HTML)
	if err != nil || detail.Post.Body.Text != "Ada ☒" || strings.Contains(detail.Editor, list[0].Token) ||
		strings.Count(markup, "<img") != 1 || !strings.Contains(markup, `<img src="`+matches.Users[0].Avatar+`"`) {
		t.Fatal(detail, err)
	}
	if _, err := ref.Update(ctx, store, Draft{Body: input}, render); !errors.Is(err, ErrBody) {
		t.Fatal("replayed deleted emoji", err)
	}
}

func TestMovedMention(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	reader, take := testdb.SQLiteQueries(t, db)
	bodies, err := messageBodies(ctx, sqlite.Wrap(reader), 1, []string{"<p>Fish &amp; chips 🌍</p>"}, "")
	if reads := take(); err != nil || reads != 0 || len(bodies) != 1 || len(bodies[0].labels) != 0 {
		t.Fatal("ordinary body", reads, err)
	}
	list, err := (UserSearch{RoomID: 1, Query: "Grace"}).Suggestions(ctx, records, 1)
	if err != nil || len(list.Users) != 1 {
		t.Fatal(list, err)
	}
	d := Draft{Body: `Hey <action-text-attachment sgid="` + list.Users[0].Token + `"></action-text-attachment>`}
	if _, err := d.Publish(ctx, events.Store{DB: records}, 1, 1, func(Post) ([]byte, error) { return []byte("sent"), nil }); err != nil {
		t.Fatal(err)
	}
	check := func(room int64, want string) {
		t.Helper()
		ref := MessageRef{Room: room, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
		detail, err := ref.Find(ctx, records)
		if err != nil || detail.Post.Body.Text != "Hey "+want {
			t.Fatal(detail.Post.Body.Text, err)
		}
	}
	check(1, "Grace")
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO rooms(name,type,creator_id) VALUES('Private','Rooms::Closed',1);
 INSERT INTO memberships(room_id,user_id) VALUES(2,1);
 UPDATE messages SET room_id=2 WHERE id=1`)
	check(2, "@someone")
	exec("INSERT INTO memberships(room_id,user_id) VALUES(2,2)")
	check(2, "Grace")
	exec("DELETE FROM memberships WHERE room_id=2 AND user_id=2")
	check(2, "@someone")
}

func TestChatDirectory(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Zoe", Email: "zoe@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO users(name,status,password_digest) VALUES
 ('Ada','active','unused'),('Ben','banned','unused'),('Cal','deactivated','unused');
 INSERT INTO avatars(user_id,data,version) VALUES(2,zeroblob(128),17);
 INSERT INTO memberships(room_id,user_id) VALUES(1,2),(1,3),(1,4)`); err != nil {
		t.Fatal(err)
	}
	pool, calls := testdb.SQLiteQueries(t, db)
	for _, room := range []int64{0, 1} {
		calls()
		page, err := (UserSearch{RoomID: room}).Suggestions(ctx, sqlite.Wrap(pool), 1)
		if n := calls(); n != 2 {
			t.Errorf("room %d used %d reads, want signing key and authorized directory", room, n)
		}
		if err != nil || len(page.Users) != 2 || page.Users[0].Name != "Ada" || page.Users[1].Name != "Zoe" || !strings.HasSuffix(page.Users[0].Avatar, "?v=p11") {
			t.Fatalf("room %d expected Ada with photo version 17 and Zoe, got %d suggestions, %v", room, len(page.Users), err)
		}
		for _, viewer := range []int64{3, 4} {
			if _, err := (UserSearch{RoomID: room}).Suggestions(ctx, records, viewer); !errors.Is(err, sql.ErrNoRows) {
				t.Errorf("inactive viewer %d in room %d: %v", viewer, room, err)
			}
		}
		for _, kind := range []string{Open, Closed} {
			people, err := roomPeople(ctx, records, 1, room, kind)
			if err != nil || len(people) != 2 {
				t.Fatalf("%s room %d expected two active people, got %d, %v", kind, room, len(people), err)
			}
			for i, p := range people {
				if p.ID != page.Users[i].ID || p.AvatarPath != page.Users[i].Avatar || p.Fixed != (p.ID == 1 && room == 0 && kind == Closed) {
					t.Fatalf("unexpected %s room %d member %d", kind, room, p.ID)
				}
			}
		}
	}
}

func TestMentionPortraits(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	list, err := (UserSearch{RoomID: 1, Query: "Grace"}).Suggestions(ctx, records, 1)
	if err != nil || len(list.Users) != 1 {
		t.Fatal(err)
	}
	grace := list.Users[0]
	tag := `<action-text-attachment sgid="` + grace.Token + `"></action-text-attachment>`
	exec := func(q string) {
		t.Helper()
		if _, execErr := db.ExecContext(t.Context(), q); execErr != nil {
			t.Fatal(execErr)
		}
	}
	exec(`INSERT INTO rooms(name,type,creator_id) VALUES('Private','Rooms::Closed',1);
 INSERT INTO memberships(room_id,user_id) VALUES(2,1)`)
	// Resolve one signed reference in two rooms, then scale to a full page.
	reader, take := testdb.SQLiteQueries(t, db)
	for _, size := range []int{2, 100} {
		sources := make([]string, size)
		for i := range sources {
			sources[i] = tag
		}
		bodies, pageBodiesErr := attachments{}.pageBodies(ctx, sqlite.Wrap(reader), func(i int) int64 { return 1 + int64(i%2) }, sources)
		if reads := take(); pageBodiesErr != nil || reads != 2 {
			t.Fatalf("%d cards: reads=%d err=%v", size, reads, pageBodiesErr)
		}
		for i, b := range bodies {
			html := string(b.content.HTML)
			if i%2 == 1 {
				if html != "@someone" {
					t.Fatal("exposed a nonmember", html)
				}
			} else if !strings.Contains(html, grace.Avatar) || !strings.Contains(html, `href="/users/2"`) || b.content.Text != "Grace" {
				t.Fatal("missing signed portrait or profile", html)
			}
		}
	}
	exec("INSERT INTO avatars(user_id,data,version) VALUES(2,zeroblob(128),17)")
	bodies, err := messageBodies(ctx, records, 1, []string{`<a href="https://example.org/">` + tag + `</a>`}, "")
	if err != nil {
		t.Fatal(err)
	}
	html := string(bodies[0].content.HTML)
	if strings.Count(html, "<a ") != 1 || !strings.Contains(html, `href="https://example.org/"`) || !strings.Contains(html, "?v=p11") {
		t.Fatal("linked mention", html)
	}
	editor, err := bodies[0].editable()
	if err != nil || !strings.Contains(string(editor.HTML), "?v=p11") || strings.Contains(string(editor.HTML), grace.Avatar) {
		t.Fatal("stale editor portrait", err)
	}
}
