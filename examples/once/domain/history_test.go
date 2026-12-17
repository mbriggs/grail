package domain

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestPermalinkPlan(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	rows, err := db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+around, 1, 1, 10000)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	got := plan.String()
	if !strings.Contains(got, "SEARCH m USING INTEGER PRIMARY KEY") ||
		strings.Count(got, "messages_room (room_id=? AND created_at") != 2 {
		t.Fatalf("want two time ranges and primary key lookups:\n%s", got)
	}
}

// Commit a deletion on a second WAL connection between two reads.
type deleteBeforeRead struct {
	sqlite.DB
	writer *sql.DB
	reads  int
	match  string
}

func (d *deleteBeforeRead) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	d.reads++
	if strings.Contains(q, d.match) {
		if _, err := d.writer.ExecContext(ctx, "DELETE FROM messages WHERE id=1"); err != nil {
			return nil, err
		}
	}
	return d.DB.QueryContext(ctx, q, args...)
}

func TestPermalinkSnapshot(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	db.SetMaxOpenConns(2)
	if _, err := SetUp(ctx, db, Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'hello','1',1);
 INSERT INTO boosts(message_id,booster_id,content,created_at) VALUES(1,1,'Hi',1),(1,1,'Bye',1)`); err != nil {
		t.Fatal(err)
	}
	h := History{Viewer: 1, Room: 1, Around: 1}
	probe := &deleteBeforeRead{writer: db, match: "FROM boosts b"}
	posts, err := sqlite.Snapshot(ctx, db, func(reader sqlite.DB) ([]Post, error) {
		probe.DB = reader
		return h.page(ctx, probe)
	})
	if err != nil || probe.reads != 2 || len(posts) != 1 || len(posts[0].Boosts) != 2 || posts[0].Boosts[0].Body.Text != "Hi" {
		t.Fatalf("%d reads, posts %v: %v", probe.reads, posts, err)
	}
	if posts, err := h.Page(ctx, db); err != nil || len(posts) != 0 {
		t.Fatal("stale after commit", posts, err)
	}
}

func TestRoomMessageCounts(t *testing.T) {
	db, _ := presenceDB(t)
	run := func(sql string) {
		t.Helper()
		if _, err := db.Exec(sql); err != nil {
			t.Fatal(err)
		}
		for _, id := range []int64{1, 2} {
			var count, actual int64
			err := db.QueryRow("SELECT messages_count,(SELECT count(*) FROM messages WHERE room_id=rooms.id) FROM rooms WHERE id=?", id).Scan(&count, &actual)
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

func TestBotHistorySnapshot(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(2)
	if _, err := db.ExecContext(ctx, "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'hello','1',1)"); err != nil {
		t.Fatal(err)
	}
	h := History{Viewer: 1, Room: 1}
	probe := &deleteBeforeRead{writer: db, match: "FROM messages m"}
	page, err := sqlite.Snapshot(ctx, db, func(reader sqlite.DB) (BotPage, error) {
		probe.DB = reader
		return h.botPage(ctx, probe)
	})
	if err != nil || probe.reads != 2 || page.Total != 1 || len(page.Posts) != 1 || page.Posts[0].Body.Text != "hello" {
		t.Fatalf("%d reads, page %v: %v", probe.reads, page, err)
	}
	if fresh, err := h.botPage(ctx, db); err != nil || fresh.Total != 0 || len(fresh.Posts) != 0 {
		t.Fatal("stale after commit", fresh, err)
	}
}
