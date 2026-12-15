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

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
)

// Each topic encodes a different set of retained positions. PostgreSQL skips
// rows held by a second connection. SQLite can see the same holes after a
// clock change, simulated here by backdating just the expired rows.
func TestRetentionPages(t *testing.T) {
	ctx := t.Context()
	t.Run("postgres", func(t *testing.T) {
		pool := testdb.Postgres(t, Migrations())
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		retentionPages(t, Postgres{DB: pool}, func() {
			_, err := tx.Exec(ctx, `SELECT position FROM grail_cable.messages WHERE (topic::int & (1 << (position::int-1))) <> 0 FOR UPDATE`)
			if err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "retention.db")
		r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{SQLiteMigrations()}}
		if err := r.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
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
