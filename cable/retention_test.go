package cable

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
)

// Each topic encodes a different set of retained positions. PostgreSQL skips
// rows held by a second connection. SQLite can see the same holes after a
// clock change, simulated here by backdating just the expired rows.
func TestRetentionPages(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		ctx := t.Context()
		pool := testdb.Postgres(t, Migrations())
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer testdb.RollbackContext(ctx, t, tx)
		retentionPages(t, Postgres{DB: pool}, func() {
			_, err := tx.Exec(ctx, `SELECT position FROM grail_cable.messages WHERE (topic::int & (1 << (position::int-1))) <> 0 FOR UPDATE`)
			if err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "retention.db")
		r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{SQLiteMigrations()}}
		if err := r.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		trimTies(t, db)
		retentionPages(t, SQLite{DB: db}, func() {
			_, err := db.ExecContext(ctx, `UPDATE grail_cable_messages SET created_at=0 WHERE (topic & (1 << (position-1))) = 0`)
			if err != nil {
				t.Fatal(err)
			}
		})
	})
}

func retentionPages(t *testing.T, db testLog, prepare func()) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var batch []Broadcast
	for mask := range 16 {
		for pos := 1; pos <= 4; pos++ {
			batch = append(batch, Broadcast{fmt.Sprint(mask), []byte{byte(pos)}})
		}
	}
	if err := db.BroadcastBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	prepare()
	if n, err := db.Trim(ctx, time.Now().Add(time.Hour), 32); err != nil || n != 32 {
		t.Fatal(n, err)
	}
	for mask := range 16 {
		var cursors []cursor
		for after := range 6 {
			cursors = append(cursors, cursor{fmt.Sprint(mask), int64(after)})
		}
		for limit := 1; limit <= 5; limit++ {
			page, err := db.readMany(ctx, cursors, limit)
			if err != nil {
				t.Fatal(err)
			}
			for i, c := range cursors {
				var want []Message
				var gap error
				if i > 4 {
					gap = ErrGap
				}
				for j := i; j < min(i+limit, 4); j++ {
					if mask&(1<<j) == 0 {
						want = nil
						gap = ErrGap
						break
					}
					want = append(want, Message{int64(j + 1), []byte{byte(j + 1)}})
				}
				check := func(path string, got []Message, err error) {
					if !errors.Is(err, gap) || !reflect.DeepEqual(got, want) {
						t.Fatalf("%s retained=%04b after=%d limit=%d got %v %v want %v %v", path, mask, i, limit, got, err, want, gap)
					}
				}
				got, err := db.Read(ctx, c.topic, c.after, limit)
				check("direct", got, err)
				check("shared", page[i].messages, page[i].err)
			}
		}
	}
}

// A covering index can visit newer messages first within one batch.
// Trimming a single tied row must leave the rest of the topic readable.
func trimTies(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	_, err := db.ExecContext(ctx, `CREATE INDEX recent ON grail_cable_messages(created_at,topic DESC,position DESC);
 INSERT INTO grail_cable_messages(topic,position,payload,created_at)
 VALUES ('b',1,x'01',0),('a',1,x'01',0),('a',2,x'02',0),('b',2,x'02',0)`)
	if err != nil {
		t.Fatal(err)
	}
	log := SQLite{DB: db}
	for i, topic := range []string{"a", "a", "b", "b"} {
		if n, err := log.Trim(ctx, time.Unix(1, 0), 1); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		var remaining int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM grail_cable_messages WHERE topic=?`, topic).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		if remaining != 1-i%2 {
			t.Fatalf("expected trim of %s before later topics", topic)
		}
		if _, err := log.Read(ctx, topic, int64(2-remaining), 2); err != nil {
			t.Fatal(err)
		}
	}
}
