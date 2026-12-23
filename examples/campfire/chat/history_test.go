package chat

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/testdb"
)

// A room page must not turn into a scan once SQLite has statistics.
func TestPermalinkPlan(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	check := func() {
		t.Helper()
		got := testdb.SQLiteReadPlan(t, db, func(reader sqlite.DB) error {
			_, err := aroundPosts(t.Context(), sqlite.Wrap(reader), 1, 1, []int64{99999, 1000}, HistoryPageSize)
			return err
		})
		if !strings.Contains(got, "SEARCH m USING INTEGER PRIMARY KEY") ||
			strings.Count(got, "messages_room (room_id=? AND created_at") != 2 {
			t.Fatalf("want two time ranges and primary key lookups:\n%s", got)
		}
		_, member, _ := strings.Cut(got, "SEARCH a USING")
		member, _, _ = strings.Cut(member, "\n")
		if !strings.Contains(member, "room_id=?") || !strings.Contains(member, "user_id=?") {
			t.Fatalf("want one membership lookup by room and user:\n%s", got)
		}
	}
	check()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO rooms(name,type,creator_id) VALUES('Quiet','Rooms::Open',1);
 WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<5000)
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 SELECT CASE WHEN n%10=0 THEN 2 ELSE 1 END,1,'hello',n,n FROM seq;
 ANALYZE`); err != nil {
		t.Fatal(err)
	}
	check()
}

// Interleave a write or inspect the plan for a particular read.
type readProbe struct {
	record.DB
	observe func(string, ...any)
	reads   int
}

func (d *readProbe) Query(ctx context.Context, q string, args ...any) (record.Rows, error) {
	d.reads++
	d.observe(q, args...)
	return d.DB.Query(ctx, q, args...)
}

func deleteMessageBefore(t *testing.T, db *sql.DB, match string) *readProbe {
	return &readProbe{observe: func(query string, _ ...any) {
		if strings.Contains(query, match) {
			if _, err := db.ExecContext(t.Context(), "DELETE FROM messages WHERE id=1"); err != nil {
				t.Fatal(err)
			}
		}
	}}
}

func beforeSecondRead(write func()) *readProbe {
	probe := &readProbe{}
	probe.observe = func(_ string, _ ...any) {
		if probe.reads == 2 {
			write()
		}
	}
	return probe
}

func TestPermalinkSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := lobbyDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(2)
	if _, err := db.ExecContext(ctx, `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'hello','1',1);
 INSERT INTO boosts(message_id,booster_id,content,created_at) VALUES(1,1,'Hi',1),(1,1,'Bye',1)`); err != nil {
		t.Fatal(err)
	}
	h := History{Viewer: 1, Room: 1, Around: []int64{1}}
	probe := deleteMessageBefore(t, db, "FROM boosts b")
	posts, err := sqlite.Snapshot(ctx, records, func(reader record.DB) ([]Post, error) {
		probe.DB = reader
		return h.page(ctx, probe)
	})
	if err != nil || probe.reads != 2 || len(posts) != 1 || len(posts[0].Boosts) != 2 || posts[0].Boosts[0].Body.Text != "Hi" {
		t.Fatalf("%d reads, posts %v: %v", probe.reads, posts, err)
	}
	if posts, err := h.Page(ctx, records); err != nil || len(posts) != 0 {
		t.Fatal("stale after commit", posts, err)
	}
}

// A read-only snapshot reads, enables and restores PRAGMA query_only.
const snapshotPragmas = 3

func TestRoomMessageCounts(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	run := func(sql string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
		for _, id := range []int64{1, 2} {
			var count, actual int64
			err := db.QueryRowContext(t.Context(), "SELECT messages_count,(SELECT count(*) FROM messages WHERE room_id=rooms.id) FROM rooms WHERE id=?", id).Scan(&count, &actual)
			if err != nil || count != actual {
				t.Fatalf("room %d counter %d, actual %d: %v", id, count, actual, err)
			}
		}
	}
	run("INSERT INTO rooms(name,type,creator_id) VALUES('Other','Rooms::Open',1)")
	run(`INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'a','a',1),(1,1,'b','b',2),(2,1,'c','c',3)`)
	run("UPDATE messages SET room_id=2 WHERE id>=2")
	run("BEGIN; DELETE FROM messages; ROLLBACK")
	run("DELETE FROM messages")
}

type countedPage struct {
	BotPage
	Total int64
}

func countAndRead(ctx context.Context, db record.DB, h History) (countedPage, error) {
	room, err := RoomFor(ctx, db, h.Viewer, h.Room)
	if err != nil {
		return countedPage{}, err
	}
	page, err := h.BotPage(ctx, db)
	return countedPage{page, room.MessagesCount}, err
}

func TestBotHistorySnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(2)
	if _, err := db.ExecContext(ctx, "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'hello','1',1)"); err != nil {
		t.Fatal(err)
	}
	h := History{Viewer: 1, Room: 1}
	probe := deleteMessageBefore(t, db, "FROM messages m")
	page, err := sqlite.Snapshot(ctx, records, func(reader record.DB) (countedPage, error) {
		probe.DB = reader
		return countAndRead(ctx, probe, h)
	})
	if err != nil || probe.reads != 2 || page.Total != 1 || len(page.Posts) != 1 || page.Posts[0].Body.Text != "hello" {
		t.Fatalf("%d reads, page %v: %v", probe.reads, page, err)
	}
	if fresh, err := countAndRead(ctx, records, h); err != nil || fresh.Total != 0 || len(fresh.Posts) != 0 {
		t.Fatal("stale after commit", fresh, err)
	}
}

func TestHistoryPreviews(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	_, err := db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<40)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT i,1,1,'caption','file-'||i,i FROM n;
 INSERT INTO message_files(message_id,filename,media_type,preview)
 SELECT id,'file-'||id,CASE WHEN id%2=0 THEN 'video/mp4' ELSE 'image/png' END,
 CASE WHEN id%4<2 THEN x'01' END FROM messages`)
	if err != nil {
		t.Fatal(err)
	}
	reader, take := testdb.SQLiteQueries(t, db)
	snapshot := sqlite.Wrap(reader)
	posts, err := (History{Viewer: 1, Room: 1}).page(ctx, snapshot)
	if reads := take(); err != nil || len(posts) != 40 || reads != 2 {
		t.Fatalf("%d posts, %d reads: %v", len(posts), reads, err)
	}
	// A damaged file caption must not displace neighboring messages,
	// suppress emoji styling, or cause the rest of the page to be retried.
	broken := strings.Repeat("<div>", 110) + "private"
	if _, execErr := db.ExecContext(t.Context(), "UPDATE messages SET body=CASE id WHEN 20 THEN ? ELSE '🎉' END WHERE id IN (19,20,21)", broken); execErr != nil {
		t.Fatal(execErr)
	}
	reports := 0
	ctx = report.WithSubscriber(ctx, "caption", func(_ context.Context, event report.Event) {
		if event.Source != "campfire.caption" || strings.Contains(event.Err.Error(), "private") {
			t.Error(event.Source, event.Err)
		}
		reports++
	})

	posts, err = (History{Viewer: 1, Room: 1}).page(ctx, snapshot)
	if reads := take(); err != nil || len(posts) != 40 || reads != 2 || reports != 1 ||
		!posts[18].Body.OnlyEmoji || posts[19].Body.Text != "" || !posts[20].Body.OnlyEmoji {
		t.Fatalf("mixed captions: %d posts, %d reads, %d reports: %v", len(posts), reads, reports, err)
	}
	keys, err := attachmentSigners(ctx, sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	var inline []string
	for _, post := range posts {
		if post.Video() != (post.ID%2 == 0) || post.HasPreview != (post.ID%4 < 2) || post.PresentationKey() != "" {
			t.Fatalf("unexpected media card %+v", post)
		}
		token, signErr := keys.file.Sign(post.FileID, time.Time{})
		if signErr != nil {
			t.Fatal(signErr)
		}
		inline = append(inline, `<div>Here: <action-text-attachment sgid="file.`+token+`"></action-text-attachment></div>`)
	}
	// The same files embedded in rich text render by name, even when a
	// preview already exists. Resolve all labels with one shared query.
	bodies, err := messageBodies(ctx, snapshot, 1, inline, "")
	if reads := take(); err != nil || len(bodies) != len(posts) || reads != 2 {
		t.Fatalf("%d inline files, %d reads: %v", len(bodies), reads, err)
	}
	for i, b := range bodies {
		if got := string(b.content.HTML); got != `<div>Here: <span class="attachment__name">`+posts[i].Filename+`</span> <span class="attachment__size">0 Bytes</span></div>` {
			t.Fatal(got)
		}
	}
}

func TestHistoryBoundary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	h := History{Viewer: 1, Room: 1}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<40)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT i,1,1,'<p>First</p>','page-'||i,1 FROM n ORDER BY i DESC`)
	reader, take := testdb.SQLiteQueries(t, db)
	snapshot := sqlite.Wrap(reader)
	check := func(first int64, more bool) {
		t.Helper()
		page, err := countAndRead(ctx, snapshot, h)
		if reads := take(); err != nil || page.More != more || len(page.Posts) != 40 || reads != 2 {
			t.Fatalf("bot page: %d posts, more=%v, reads=%d: %v", len(page.Posts), page.More, reads, err)
		}

		posts, err := h.page(ctx, snapshot)
		if reads := take(); err != nil || len(posts) != 40 || reads != 2 {
			t.Fatalf("web page: %d posts, reads=%d: %v", len(posts), reads, err)
		}
		for i, post := range posts {
			if post.ID != first+int64(i) || post.ID != page.Posts[i].ID || post.Body.Text != "First" || page.Posts[i].Body.Text != "First" {
				t.Fatal(i, post, page.Posts[i])
			}
		}
		posts[0].Body.Text = "caller edit"
	}
	check(1, false)
	// The lookahead row must not trigger a signing key or emoji lookup.
	exec(`UPDATE messages SET body='<action-text-attachment sgid="bad"></action-text-attachment> :wave:' WHERE id=1;
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'First','page-41',1)`)
	check(2, true)
	check(2, true)
}

// Resolve the session before a concurrent ban. The membership survives
// the ban, but a history snapshot started afterward must reject the viewer.
func TestHistoryAccess(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	viewer, err := accounts.CurrentViewer(ctx, records, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 VALUES(1,2,'private','a',1),(1,2,'later','b',2);
 UPDATE users SET role='administrator' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	if err := accounts.SetBan(ctx, events.Store{DB: records}, 2, viewer.UserID, true); err != nil {
		t.Fatal(err)
	}
	if ok, err := Member(ctx, records, viewer.UserID, 1); err != nil || ok {
		t.Error("banned viewer admitted", ok, err)
	}
	if id, err := NewestRoom(ctx, records, viewer.UserID); !errors.Is(err, sql.ErrNoRows) {
		t.Error("room index exposed", id, err)
	}
	for _, preferred := range []int64{0, 1, 999} {
		if id, err := LastRoom(ctx, records, viewer.UserID, preferred); !errors.Is(err, sql.ErrNoRows) {
			t.Error("welcome exposed", id, err)
		}
	}
	if _, err := SharedRoom(ctx, records, viewer.UserID, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Error("shared room exposed", err)
	}
	if page, err := countAndRead(ctx, records, History{Viewer: viewer.UserID, Room: 1}); !errors.Is(err, sql.ErrNoRows) || page.Total != 0 {
		t.Errorf("banned viewer received the private message count %d, %v", page.Total, err)
	}
	for _, h := range []History{{}, {Around: []int64{1}}, {Before: 2}, {After: 1}, {After: 2}} {
		h.Viewer, h.Room = viewer.UserID, 1
		if posts, err := h.Page(ctx, records); !errors.Is(err, sql.ErrNoRows) || len(posts) != 0 {
			t.Errorf("history %+v returned %d posts, %v", h, len(posts), err)
		}
	}
}

func TestRoomTimelineSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(2)
	if _, err := db.ExecContext(t.Context(), "UPDATE rooms SET name='Before' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	h := History{Viewer: 2, Room: 1}
	publish := func() {
		t.Helper()
		_, err := db.ExecContext(ctx, `BEGIN IMMEDIATE;
 UPDATE rooms SET name='After' WHERE id=1;
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'new post','new',1);
 COMMIT`)
		if err != nil {
			t.Fatal(err)
		}
	}
	probe := beforeSecondRead(publish)
	page, err := sqlite.Snapshot(ctx, sqlite.Wrap(db), func(reader record.DB) (Timeline, error) {
		probe.DB = reader
		return h.timeline(ctx, probe)
	})
	if err != nil || page.Name != "Before" || len(page.Posts) != 0 || probe.reads != 2 {
		t.Fatalf("room %q showed %d posts in %d reads: %v", page.Name, len(page.Posts), probe.reads, err)
	}
	pool, calls := testdb.SQLiteQueries(t, db)
	poolRecords := sqlite.Wrap(pool)
	h.Around = []int64{99}
	page, err = h.Timeline(ctx, poolRecords)
	// BEGIN, header, missing anchor, latest page, boosts, COMMIT.
	if n := calls(); err != nil || n != 6+snapshotPragmas || page.Name != "After" || len(page.Posts) != 1 || page.Posts[0].Body.Text != "new post" {
		t.Fatalf("after publish: %d calls, %+v, %v", n, page, err)
	}
	if _, execErr := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE room_id=1 AND user_id=2"); execErr != nil {
		t.Fatal(execErr)
	}
	page, err = h.Timeline(ctx, poolRecords)
	if n := calls(); !errors.Is(err, sql.ErrNoRows) || n != 3+snapshotPragmas || page.Name != "" || len(page.Posts) != 0 {
		t.Fatalf("after removal: %d calls, %+v, %v", n, page, err)
	}
}
