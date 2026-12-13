package web

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/cable"
	"grail/cache"
	"grail/internal/testdb"
	"grail/record"
)

type countedQueries struct {
	record.DB
	calls atomic.Int64
}

func (q *countedQueries) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.calls.Add(1)
	return q.DB.Query(ctx, sql, args...)
}

func TestConcurrentMessageRender(t *testing.T) {
	db := testdb.Postgres(t, os.DirFS("../db/migrate"))
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES('Ada','ada@example.org','fixture');
 INSERT INTO rooms(creator_id,name,kind) VALUES(1,'Team','closed');
 INSERT INTO messages(room_id,creator_id,body) VALUES(1,1,'first version');`)
	if err != nil {
		t.Fatal(err)
	}
	q := &countedQueries{DB: db}
	renderer := messageRenderer{db: q, cache: cache.NewMemory[string](1 << 20)}
	log := cable.Postgres{DB: db}
	check := func(position int64, want string) {
		t.Helper()
		entries, err := log.Read(ctx, "messages:1", position-1, 1)
		if err != nil || len(entries) != 1 {
			t.Fatal(entries, err)
		}
		q.calls.Store(0)
		var group sync.WaitGroup
		for range 32 {
			group.Go(func() {
				html, err := renderer.render(1, entries[0])
				if err != nil || !strings.Contains(html, want) || strings.Contains(html, "/edit") {
					t.Errorf("unexpected fragment: %q %v", html, err)
				}
			})
		}
		group.Wait()
		if calls := q.calls.Load(); calls != 2 {
			t.Fatalf("expected one message and one creator query, got %d", calls)
		}
	}
	check(1, "first version")
	if _, err = db.Exec(ctx, "UPDATE messages SET body='edited version'"); err != nil {
		t.Fatal(err)
	}
	check(2, "edited version")
}
