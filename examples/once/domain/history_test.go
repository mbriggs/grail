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

// Delete on a separate WAL connection after reading the anchor but before
// resolving its boosts. No committed state contains the anchor by itself.
type deleteBeforeBoosts struct {
	sqlite.DB
	writer *sql.DB
	reads  int
}

func (d *deleteBeforeBoosts) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	d.reads++
	if strings.Contains(q, "FROM boosts b") {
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
	probe := &deleteBeforeBoosts{writer: db}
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
