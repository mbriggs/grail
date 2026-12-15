package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/examples/campfire/chat"
	"grail/examples/campfire/web"
	"grail/internal/testdb"
	"grail/report"
)

func TestMessages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	ada, join := installed(t, db)
	bea := newBrowser(web.Routes(db))
	expect(t, bea.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[name]", "Bea")
	data.Set("user[email_address]", "bea@example.org")
	expect(t, bea.request(join, data, nil), 302, "/")
	expect(t, bea.request("/rooms/1", nil, nil), 200, "")
	const path = "/rooms/1/messages"
	expect(t, ada.request(path, nil, nil), 204, "")
	expect(t, ada.request(path, url.Values{"message[body]": {" "}}, nil), 422, "")
	post := url.Values{"message[body]": {"<script>alert(1)</script> fish AND chips"}, "message[creator_id]": {"2"}, "message[imported]": {"1"}, "message[client_message_id]": {"same"}}
	expect(t, ada.request(path, post, nil), 302, "/rooms/1")
	first, err := chat.Messages.Find(ctx, db, 1)
	check(t, err)
	if first.CreatorID != 1 || first.ClientMessageID != "same" {
		t.Fatal("message attribution")
	}
	expect(t, ada.request(path, post, nil), 302, "/rooms/1")
	m, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(2)).First(ctx, db)
	check(t, err)
	if m.UnreadAt == nil || !m.UnreadAt.Equal(first.CreatedAt) {
		t.Fatal("first unread time lost")
	}
	res := bea.request(path+"?q=fish+AND", nil, nil)
	expect(t, res, 200, "")
	if strings.Count(res.Body.String(), "&lt;script&gt;") != 2 || strings.Contains(res.Body.String(), "<script>") {
		t.Fatal("escaped search results missing")
	}
	expect(t, bea.request("/rooms/1/read", url.Values{"last_id": {"1"}}, nil), 204, "")
	m, err = chat.Memberships.Find(ctx, db, m.ID)
	check(t, err)
	if m.UnreadAt == nil {
		t.Fatal("stale acknowledgement cleared newer mail")
	}
	expect(t, bea.request("/rooms/1/read", url.Values{"last_id": {"2"}}, nil), 204, "")
	m, err = chat.Memberships.Find(ctx, db, m.ID)
	check(t, err)
	if m.UnreadAt != nil {
		t.Fatal("still unread")
	}
	edit := url.Values{"_method": {"PATCH"}, "message[body]": {"revised"}}
	remove := url.Values{"_method": {"DELETE"}}
	expect(t, bea.request(path+"/1/edit", nil, nil), 403, "")
	expect(t, bea.request(path+"/1", edit, nil), 403, "")
	expect(t, bea.request(path+"/1", remove, nil), 403, "")
	expect(t, ada.request(path+"/1", edit, nil), 302, path+"/1")
	expect(t, ada.request(path+"/1", nil, nil), 200, "")
	expect(t, bea.request(path, post, nil), 302, "/rooms/1")
	expect(t, ada.request(path+"/3", edit, nil), 302, path+"/3")
	expect(t, ada.request(path+"/3", remove, nil), 302, "/rooms/1")
	expect(t, ada.request(path+"/2", remove, nil), 302, "/rooms/1")
	expect(t, bea.request(path+"?q=fish", nil, nil), 204, "")
	room, err := chat.Rooms.Find(ctx, db, 1)
	check(t, err)
	if room.MessagesCount != 1 {
		t.Fatal("bad room count")
	}
	expect(t, ada.request("/rooms/closeds", url.Values{"room[name]": {"Private"}, "user_ids[]": {"1"}}, nil), 302, "/rooms/2")
	expect(t, bea.request("/rooms/2/messages", post, nil), 404, "")
	expect(t, ada.request("/rooms/2/messages/1", remove, nil), 404, "")
	expect(t, ada.request("/rooms/2/messages?before=1", nil, nil), 404, "")
	expect(t, ada.request("/rooms/2/messages", post, nil), 302, "/rooms/2")
	expect(t, bea.request("/rooms/2/messages/4", nil, nil), 404, "")
}

func TestMessagePages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	installed(t, db)
	_, err := db.Exec(ctx, `INSERT INTO messages(room_id,creator_id,body,created_at) SELECT 1,1,'row '||n,now() FROM generate_series(1,85) n`)
	check(t, err)
	u := chat.User{ID: 1}
	for _, tc := range []struct{ before, after, first, last int64 }{{0, 0, 46, 85}, {46, 0, 6, 45}, {6, 0, 1, 5}, {0, 5, 6, 45}, {0, 45, 46, 85}} {
		page, err := u.MessagesPage(ctx, db, 1, chat.Cursor{Before: tc.before, After: tc.after})
		check(t, err)
		if int64(len(page)) != tc.last-tc.first+1 {
			t.Fatal(len(page))
		}
		for i, m := range page {
			if m.ID != tc.first+int64(i) || m.Creator == nil {
				t.Fatalf("wrong order or missing creator at %d", i)
			}
		}
	}
	if _, err := u.MessagesPage(ctx, db, 1, chat.Cursor{After: 999}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestRoomRoutePrecedence(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	expect(t, b.request("/rooms/opens/new", nil, nil), 200, "")
	expect(t, b.request("/rooms/opens/1", nil, nil), 302, "/rooms/1")
	// Journey recognizes the nested message collection first. "opens"
	// fails the positive room ID check before any room action can run.
	expect(t, b.request("/rooms/opens/messages", nil, nil), 404, "")
	expect(t, b.request("/rooms/1/messages", nil, nil), 204, "")
	req := httptest.NewRequest("HEAD", "/rooms/1/messages", nil)
	req.AddCookie(b.cookies["session_token"])
	head := httptest.NewRecorder()
	b.handler.ServeHTTP(head, req)
	expect(t, head, 204, "")
	_, err := db.Exec(t.Context(), `INSERT INTO messages(room_id,creator_id,body,created_at) SELECT 1,1,'row '||n,now() FROM generate_series(1,85) n`)
	check(t, err)
	expect(t, b.request("/rooms/1/messages/43/edit", nil, nil), 200, "")
	res := b.request("/rooms/1/@43", nil, nil)
	expect(t, res, 200, "")
	if strings.Count(res.Body.String(), "<article ") != 81 || !strings.Contains(res.Body.String(), `id="message-43" class="anchor"`) {
		t.Fatal("anchor did not load surrounding pages")
	}
}

func TestMessageTransaction(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	installed(t, db)
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES ('Bea','bea@example.org','unused');
 INSERT INTO memberships(room_id,user_id) VALUES (1,2);
 ALTER TABLE memberships ADD CONSTRAINT no_unread CHECK (unread_at IS NULL)`)
	check(t, err)
	u := chat.User{ID: 1}
	if _, err := u.Post(ctx, db, 1, chat.Post{Body: "rolled back"}); err == nil {
		t.Fatal("expected failed unread update")
	}
	msg, err := u.Post(ctx, db, 1, chat.Post{Body: "historic", Imported: true})
	check(t, err)
	room, err := chat.Rooms.Find(ctx, db, 1)
	check(t, err)
	results, err := u.MessagesPage(ctx, db, 1, chat.Cursor{})
	check(t, err)
	if room.MessagesCount != 1 || len(results) != 1 || results[0].ID != msg.ID {
		t.Fatal("partial message creation")
	}
	_, err = db.Exec(ctx, "UPDATE memberships SET involvement='invisible' WHERE user_id=2")
	check(t, err)
	_, err = u.Post(ctx, db, 1, chat.Post{Body: "invisible"})
	check(t, err)
}

func TestMessageMembershipDuringWrite(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"post", "edit"} {
		for _, outcome := range []string{"commit", "rollback"} {
			t.Run(op+"/"+outcome, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				db := database(t)
				installed(t, db)
				_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES ('Bea','bea@example.org','unused');
 INSERT INTO memberships(room_id,user_id) VALUES (1,2)`)
				check(t, err)
				author := chat.User{ID: 2}
				original, err := author.Post(ctx, db, 1, chat.Post{Body: "before", Imported: true})
				check(t, err)
				tx, err := db.Begin(ctx)
				check(t, err)
				defer tx.Rollback(ctx)
				_, err = tx.Exec(ctx, `SELECT id FROM rooms WHERE id=1 FOR UPDATE;
 DELETE FROM memberships WHERE room_id=1 AND user_id=2`)
				check(t, err)

				conn, err := db.Acquire(ctx)
				check(t, err)
				pid := int32(conn.Conn().PgConn().PID())
				done := make(chan error, 1)
				go func() {
					defer conn.Release()
					input := chat.Post{Rich: true, Body: "<p>changed</p>"}
					if op == "post" {
						_, err := author.Post(ctx, conn, 1, input)
						done <- err
					} else {
						done <- author.ReviseMessage(ctx, conn, 1, original.ID, input)
					}
				}()
				testdb.WaitForBlock(t, ctx, tx, pid, done)
				wantBody, wantRows, wantEffects := "before", 1, 0
				if outcome == "commit" {
					check(t, tx.Commit(ctx))
					if err := <-done; !errors.Is(err, pgx.ErrNoRows) {
						t.Fatalf("revoked author: %v", err)
					}
				} else {
					check(t, tx.Rollback(ctx))
					check(t, <-done)
					if op == "post" {
						wantRows, wantEffects = 2, 1
					} else {
						wantBody = "changed"
					}
				}
				var body string
				var rows, unread, jobs int
				check(t, db.QueryRow(ctx, `SELECT body, (SELECT count(*) FROM messages),
 (SELECT count(*) FROM memberships WHERE unread_at IS NOT NULL),
 (SELECT count(*) FROM grail_jobs.pending WHERE queue='campfire.broadcast_unread')
 FROM messages WHERE id=$1`, original.ID).Scan(&body, &rows, &unread, &jobs))
				if body != wantBody || rows != wantRows || unread != wantEffects || jobs != wantEffects {
					t.Fatal(body, rows, unread, jobs)
				}
			})
		}
	}
}

func TestMessageTrace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	admin, join := installed(t, db)
	member := newBrowser(web.Routes(db))
	expect(t, member.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[email_address]", "bea@example.org")
	expect(t, member.request(join, data, nil), 302, "/")
	expect(t, member.request("/rooms/1", nil, nil), 200, "")
	type trace struct {
		Steps                     []int
		Unread                    bool
		Count, Matches, Remaining int64
	}
	var got, want trace
	const path = "/rooms/1/messages"
	step := func(b *browser, endpoint string, data url.Values) {
		got.Steps = append(got.Steps, b.request(endpoint, data, nil).Code)
	}
	step(admin, path, nil)
	expect(t, admin.request(path, url.Values{"message[body]": {"Fish AND chips"}}, nil), 302, "/rooms/1")
	m, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(2)).First(ctx, db)
	check(t, err)
	got.Unread = m.UnreadAt != nil
	room, err := chat.Rooms.Find(ctx, db, 1)
	check(t, err)
	got.Count = room.MessagesCount
	edit := url.Values{"_method": {"PATCH"}, "message[body]": {"Revised"}}
	remove := url.Values{"_method": {"DELETE"}}
	step(member, path+"/1", edit)
	step(member, path+"/1", remove)
	step(admin, path+"/1", edit)
	step(admin, path+"/1", nil)
	results, err := (chat.User{ID: m.UserID}).MessagesPage(ctx, db, 1, chat.Cursor{Search: "Revised"})
	check(t, err)
	got.Matches = int64(len(results))
	expect(t, admin.request(path+"/1", remove, nil), 302, "/rooms/1")
	room, err = chat.Rooms.Find(ctx, db, 1)
	check(t, err)
	got.Remaining = room.MessagesCount
	raw, err := os.ReadFile("testdata/messages.json")
	check(t, err)
	check(t, json.Unmarshal(raw, &want))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Go %+v, Rails %+v", got, want)
	}
}

func TestTimelineRevalidation(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	admin, join := installed(t, db)
	member := newBrowser(web.Routes(db))
	expect(t, member.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[name]", "Member")
	data.Set("user[email_address]", "member@example.org")
	expect(t, member.request(join, data, nil), 302, "/")
	expect(t, member.request("/rooms/1", nil, nil), 200, "")
	const path = "/rooms/1/messages"
	expect(t, admin.request(path, url.Values{"message[body]": {"<b>Hello</b><script>alert(1)</script>"}, "message[format]": {"html"}}, nil), 302, "/rooms/1")
	get := func(b *browser, etag string, status int) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		for _, cookie := range b.cookies {
			r.AddCookie(cookie)
		}
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		b.handler.ServeHTTP(w, r)
		expect(t, w, status, "")
		return w
	}
	first := get(admin, "", 200)
	tag := first.Header().Get("ETag")
	if tag == "" || !strings.Contains(first.Body.String(), "/edit") || strings.Contains(first.Body.String(), "<script>") {
		t.Fatal(first.Body.String())
	}
	if w := get(admin, tag, 304); w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
	second := get(member, tag, 200)
	if strings.Contains(second.Body.String(), "/edit") || !strings.Contains(second.Body.String(), "Hello") || strings.Contains(second.Body.String(), "<script>") {
		t.Fatal(second.Body.String())
	}
	tag = second.Header().Get("ETag")
	_, err := db.Exec(ctx, "UPDATE users SET name='Renamed' WHERE id=1")
	check(t, err)
	changed := get(member, tag, 200)
	if !strings.Contains(changed.Body.String(), "Renamed") {
		t.Fatal(changed.Body.String())
	}
	_, err = db.Exec(ctx, "DELETE FROM memberships WHERE room_id=1 AND user_id=2")
	check(t, err)
	for _, validator := range []string{changed.Header().Get("ETag"), ""} {
		if w := get(member, validator, 404); strings.Contains(w.Body.String(), "Hello") || strings.Contains(w.Body.String(), "Renamed") {
			t.Fatal("revoked viewer received cached article")
		}
	}
}

func TestMessageCorrelation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	ada, _ := installed(t, db)
	const path = "/rooms/1/messages"
	const key = "message[client_message_id]"
	post := url.Values{"message[body]": {"Note"}}
	for _, invalid := range []string{"bad\xff", "bad\x00", strings.Repeat("é", 128)} {
		post.Set(key, invalid)
		expect(t, ada.request(path, post, nil), 422, "")
	}
	client := strings.Repeat("é", 127) + "!"
	post.Set(key, client)
	for range 2 {
		expect(t, ada.request(path, post, nil), 302, "/rooms/1")
	}
	post.Del(key)
	expect(t, ada.request(path, post, nil), 302, "/rooms/1")
	expect(t, ada.request(path, post, nil), 302, "/rooms/1")
	edit := url.Values{"_method": {"PATCH"}, "message[body]": {"Edited"}, key: {"different"}}
	expect(t, ada.request(path+"/2", edit, nil), 302, path+"/2")
	rows, err := chat.Messages.Order(chat.Messages.ID.Asc()).All(ctx, db)
	check(t, err)
	if len(rows) != 4 || rows[0].Body != "Note" || rows[1].Body != "Edited" || rows[0].ClientMessageID != client || rows[1].ClientMessageID != client {
		t.Fatal("correlation must not select a record or change on edit", rows)
	}
	if rows[2].ClientMessageID == "" || rows[3].ClientMessageID == "" || rows[2].ClientMessageID == rows[3].ClientMessageID {
		t.Fatal("missing IDs should receive independent database defaults")
	}
}

// A blank edit is rejected after locking the message and checking for
// a retained attachment. Only a clean rollback can redisplay the editor.
func TestMessageEditRollback(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	b, _ := installed(t, db)
	expect(t, b.request("/rooms/1/messages", url.Values{"message[body]": {"Original"}}, nil), 302, "/rooms/1")
	cfg := db.Config()
	cfg.MaxConns = 1
	fault := &testdb.CommandFault{}
	cfg.ConnConfig.Tracer = fault
	requests, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	defer requests.Close()
	var events []report.Event
	ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { events = append(events, e) })
	routes := web.Routes(requests)
	b.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Turbo-Frame", "edit_message_1")
		routes.ServeHTTP(w, r.WithContext(ctx))
	})
	reject := func() *httptest.ResponseRecorder {
		return b.request("/rooms/1/messages/1", url.Values{"_method": {"PATCH"}, "message[body]": {" "}}, nil)
	}
	clean := reject()
	expect(t, clean, 422, "")
	if !strings.Contains(clean.Body.String(), chat.ErrBody.Error()) || len(events) != 0 {
		t.Fatal("missing validation or unexpected report", clean.Body, events)
	}
	fault.Prefix = "rollback"
	failed := reject()
	fault.Check(t)
	expect(t, failed, 500, "")
	if strings.Contains(failed.Body.String(), context.Canceled.Error()) || strings.Contains(failed.Body.String(), chat.ErrBody.Error()) {
		t.Fatal("rendered failed rollback", failed.Body)
	}
	if len(events) != 1 || events[0].Handled || !errors.Is(events[0].Err, chat.ErrBody) || !errors.Is(events[0].Err, context.Canceled) {
		t.Fatal("expected both causes in one report", events)
	}
	msg, err := chat.Messages.Find(ctx, db, 1)
	check(t, err)
	if msg.Body != "Original" {
		t.Fatal(msg.Body)
	}
}

func TestMessageEditFrame(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	const path = "/rooms/1/messages/1"
	expect(t, b.request("/rooms/1/messages", url.Values{"message[body]": {"<b>Original</b>"}, "message[format]": {"html"}}, nil), 302, "/rooms/1")
	full := b.request(path+"/edit", nil, nil)
	expect(t, full, 200, "")
	if full.Header().Get("Vary") != "Turbo-Frame" {
		t.Fatal(full.Header())
	}
	handler := b.handler
	frame := "edit_message_1"
	b.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept")
		r.Header.Set("Turbo-Frame", frame)
		handler.ServeHTTP(w, r)
	})
	part := b.request(path+"/edit", nil, nil)
	expect(t, part, 200, "")
	checkVary := func(w *httptest.ResponseRecorder) {
		t.Helper()
		if got := strings.Join(w.Header().Values("Vary"), ","); got != "Accept,Turbo-Frame" {
			t.Errorf("frame variation %q", got)
		}
	}
	checkVary(part)
	normalize := func(s string) string { return csrf.ReplaceAllString(s, "TOKEN") }
	html := part.Body.String()
	if !strings.HasPrefix(html, `<turbo-frame id="edit_message_1"`) || !csrf.MatchString(html) ||
		strings.Contains(html, "<script") || !strings.Contains(html, "Original") {
		t.Fatal(html)
	}
	if !strings.Contains(normalize(full.Body.String()), normalize(html)) || !strings.HasPrefix(full.Body.String(), "<!doctype html>") {
		t.Fatal("full page did not include the same editor")
	}
	const raw = "</textarea><script>alert(1)</script>"
	for _, requested := range []string{"edit_message_1", "edit_message_2"} {
		frame = requested
		bad := b.requestFile(path, url.Values{"_method": {"PATCH"}, "message[body]": {raw}, "message[remove_attachment]": {"1"}}, attachmentField, "test.txt", []byte("conflict"))
		expect(t, bad, 422, "")
		checkVary(bad)
		body := bad.Body.String()
		if strings.Contains(body, "<!doctype html>") != (frame != "edit_message_1") || !strings.Contains(body, `role="alert"`) {
			t.Fatalf("wrong error response for %s", frame)
		}
		if !strings.Contains(body, "&lt;/textarea&gt;&lt;script&gt;") || strings.Contains(body, "Original") || strings.Contains(body, raw) {
			t.Fatal(body)
		}
	}
	stored, err := chat.Messages.Find(t.Context(), db, 1)
	check(t, err)
	if stored.Body != "Original" || stored.Filename != "" {
		t.Fatal(stored)
	}
	expect(t, b.request(path, url.Values{"_method": {"PATCH"}, "message[body]": {"Edited"}}, nil), 302, path)
}
