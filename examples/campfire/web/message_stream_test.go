package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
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
	t.Parallel()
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
	check := func(position int64, want string, queries int64) {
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
		if calls := q.calls.Load(); calls != queries {
			t.Fatalf("expected %d shared render queries, got %d", queries, calls)
		}
	}
	check(1, "first version", 3)
	if _, err = db.Exec(ctx, "UPDATE messages SET body='edited version'"); err != nil {
		t.Fatal(err)
	}
	check(2, "edited version", 3)
	// One boost query and one booster preload serve the entire fan-out.
	for i, n := range []int{1, 40} {
		_, err = db.Exec(ctx, "INSERT INTO boosts(message_id,booster_id,content) SELECT 1,1,'Nice ' || i FROM generate_series(1,$1::int) i", n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = chat.Messages.Touch(ctx, db, 1); err != nil {
			t.Fatal(err)
		}
		check(int64(i+3), fmt.Sprintf("Nice %d", n), 4)
	}
	// A single catalog query serves all boosts, messages and subscribers.
	_, err = db.Exec(ctx, `INSERT INTO custom_emojis(name,image,content_type) VALUES('wave','x','image/png');
 UPDATE boosts SET content=':wave:';
 UPDATE messages SET body=':wave: :wave:'`)
	if err != nil {
		t.Fatal(err)
	}
	check(5, `alt=":wave:"`, 5)
}

func roomViewers(b testing.TB, n int64) (*pgxpool.Pool, []chat.Visit) {
	db := testdb.Postgres(b, os.DirFS("../db/migrate"))
	ctx := b.Context()
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest)
 SELECT 'viewer',i||'@example.org','fixture' FROM generate_series(1,128) i;
 INSERT INTO rooms(creator_id,name,kind) VALUES(1,'Team','closed');
 INSERT INTO messages(room_id,creator_id,body) VALUES(1,1,'broadcast');
 INSERT INTO memberships(room_id,user_id) SELECT 1,id FROM users;
 INSERT INTO sessions(user_id,token_digest,user_agent,ip_address) SELECT id,id::text,'agent','local' FROM users ORDER BY users.id;`)
	if err != nil {
		b.Fatal(err)
	}
	var visits []chat.Visit
	for id := int64(1); id <= n; id++ {
		v, err := (chat.Session{ID: id, UserID: id}).Visit(ctx, db, 1)
		if err != nil {
			b.Fatal(err)
		}
		visits = append(visits, v)
	}
	return db, visits
}

// Hold the first query after PostgreSQL has returned its result. A later
// check must start a new snapshot even while the first caller is waiting.
type heldQuery struct {
	record.DB
	started, release chan struct{}
	first            atomic.Bool
}

func (q *heldQuery) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows, err := q.DB.Query(ctx, sql, args...)
	if q.first.CompareAndSwap(false, true) {
		close(q.started)
		select {
		case <-q.release:
		case <-ctx.Done():
		}
	}
	return rows, err
}

func TestMessageRevocation(t *testing.T) {
	t.Parallel()
	db, visits := roomViewers(t, 4)
	ctx := t.Context()
	q := &heldQuery{DB: db, started: make(chan struct{}), release: make(chan struct{})}
	r := messageRenderer{db: q, cache: cache.NewMemory[string](1 << 20)}
	event := cable.Message{Position: 1, Payload: []byte(`{"action":"refresh","id":1}`)}
	b, _ := r.enqueue(visits[0])
	defer func() {
		close(q.release)
		<-b.done
		if b.err != nil || !b.allowed[0] {
			t.Errorf("original snapshot lost: %v", b.err)
		}
	}()
	<-q.started
	_, err := db.Exec(ctx, `DELETE FROM memberships WHERE user_id=1;
 INSERT INTO memberships(user_id,room_id) VALUES(1,1);
 DELETE FROM sessions WHERE user_id=2;
 UPDATE users SET status='deactivated' WHERE id=3`)
	if err != nil {
		t.Fatal(err)
	}
	html, err := r.delivery(ctx, 1, event, visits[0])
	if !errors.Is(err, actioncable.ErrReject) || html != "" {
		t.Fatal("stale authorization", html, err)
	}
	fresh, err := (chat.Session{ID: 1, UserID: 1}).Visit(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	mixed := []chat.Visit{fresh, visits[0], visits[3], visits[1], visits[2], fresh, visits[0]}
	got, err := chat.AllowedVisits(ctx, db, mixed)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range mixed {
		want, err := v.Allowed(ctx, db)
		if err != nil || got[i] != want {
			t.Fatalf("visit %d allowed=%v want=%v err=%v", i, got[i], want, err)
		}
	}
}

// A render can outlive the membership that requested it. Only the article
// is shared between subscribers. Every delivery needs its own final check.
func TestRevocationDuringMessageRender(t *testing.T) {
	t.Parallel()
	db, visits := roomViewers(t, 2)
	ctx := t.Context()
	log := cable.Postgres{DB: db}
	head, err := log.Head(ctx, "messages:1")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an imported slot with an invalid signature.
	_, err = db.Exec(ctx, `UPDATE messages SET body='edited',
 body_html='<p>edited <action-text-attachment sgid="private-token">forged</action-text-attachment></p>' WHERE id=1`)
	if err != nil {
		t.Fatal(err)
	}
	events, err := log.Read(ctx, "messages:1", head, 2)
	if err != nil || len(events) != 1 {
		t.Fatal(len(events), err)
	}
	event := events[0]
	var payload map[string]any
	if err := json.Unmarshal(event.Payload, &payload); err != nil || len(payload) != 2 || payload["id"] != float64(1) || payload["action"] != "replace" {
		t.Fatal("expected only the change reference", err)
	}
	q := &heldQuery{DB: db, started: make(chan struct{}), release: make(chan struct{})}
	r := messageRenderer{db: q, links: linkVerifier(nil), cache: cache.NewMemory[string](1 << 20)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		html, err := r.delivery(ctx, 1, event, visits[0])
		if html != "" || !errors.Is(err, actioncable.ErrReject) {
			t.Errorf("delivery to revoked visit returned %d bytes, %v", len(html), err)
		}
	}()
	select {
	case <-q.started:
	case <-done:
		t.Fatal("delivery ended before render")
	}
	_, err = db.Exec(ctx, `DELETE FROM memberships WHERE user_id=1;
 INSERT INTO memberships(user_id,room_id) VALUES(1,1)`)
	close(q.release)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	html, err := r.delivery(ctx, 1, event, visits[1])
	if err != nil || !strings.Contains(html, "edited") || strings.Contains(html, "private-token") || strings.Contains(html, "forged") {
		t.Fatal("incorrect shared article", err)
	}
	if html, err := r.delivery(ctx, 1, event, visits[0]); html != "" || !errors.Is(err, actioncable.ErrReject) {
		t.Fatal("cached delivery restored revoked visit", err)
	}
}

func TestConcurrentMessageDelivery(t *testing.T) {
	t.Parallel()
	db, visits := roomViewers(t, 128)
	ctx := t.Context()
	if _, err := db.Exec(ctx, "DELETE FROM sessions WHERE user_id % 2 = 0"); err != nil {
		t.Fatal(err)
	}
	r := messageRenderer{db: db, cache: cache.NewMemory[string](1 << 20)}
	event := cable.Message{Position: 1, Payload: []byte(`{"action":"append","id":1}`)}
	var group sync.WaitGroup
	for i, v := range visits {
		group.Go(func() {
			html, err := r.delivery(ctx, 1, event, v)
			if (i+1)%2 == 0 {
				if html != "" || !errors.Is(err, actioncable.ErrReject) {
					t.Errorf("revoked viewer %d got %q, %v", i+1, html, err)
				}
			} else if err != nil || !strings.Contains(html, "broadcast") {
				t.Errorf("active viewer %d got %q, %v", i+1, html, err)
			}
		})
	}
	group.Wait()
}

func BenchmarkMessageDelivery(b *testing.B) {
	db, visits := roomViewers(b, 128)
	ctx := b.Context()
	for _, n := range []int{1, 32, 128} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			q := &countedQueries{DB: db}
			r := messageRenderer{db: q, cache: cache.NewMemory[string](1 << 20)}
			event := cable.Message{Payload: []byte(`{"action":"append","id":1}`)}
			for b.Loop() {
				event.Position++
				var group sync.WaitGroup
				for _, v := range visits[:n] {
					group.Go(func() {
						html, err := r.delivery(ctx, 1, event, v)
						if err != nil || html == "" {
							b.Error("delivery failed", err)
						}
					})
				}
				group.Wait()
			}
			b.ReportMetric(float64(q.calls.Load())/float64(b.N), "queries/broadcast")
		})
	}
}
