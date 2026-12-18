package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

type countedQueries struct {
	record.DB
	calls atomic.Int64
}

func (q *countedQueries) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.calls.Add(1)
	return q.DB.Query(ctx, sql, args...)
}

type blockedRender struct {
	record.DB
	release chan struct{}
	calls   atomic.Int64
}

func (db *blockedRender) Query(context.Context, string, ...any) (pgx.Rows, error) {
	db.calls.Add(1)
	<-db.release
	return nil, pgx.ErrNoRows
}

// Hold the lookup until all callers are blocked in the same flight.
// A missing message produces a removal rather than a stale article.
func TestConcurrentMessageRender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := &blockedRender{release: make(chan struct{})}
		renderer := messageRenderer{db: db}
		event := cable.Message{Position: 1, Payload: []byte(`{"action":"append","id":1}`)}
		render := func() {
			html, err := renderer.render(1, event)
			if err != nil || !strings.Contains(html, `action="remove"`) {
				t.Errorf("unexpected removal: %q %v", html, err)
			}
		}
		var group sync.WaitGroup
		for range 32 {
			group.Go(render)
		}
		synctest.Wait()
		close(db.release)
		group.Wait()
		if got := db.calls.Load(); got != 1 {
			t.Fatalf("overlapping lookups: %d", got)
		}
		render()
		if got := db.calls.Load(); got != 2 {
			t.Fatalf("lookups after replay: %d", got)
		}
	})
}

func TestMessageRenderQueries(t *testing.T) {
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
	log := cable.Postgres{DB: db}
	check := func(position int64, want string, queries int64) {
		t.Helper()
		entries, err := log.Read(ctx, "messages:1", position-1, 1)
		if err != nil || len(entries) != 1 {
			t.Fatal(entries, err)
		}
		q.calls.Store(0)
		renderer := messageRenderer{db: q}
		html, err := renderer.render(1, entries[0])
		if err != nil || !strings.Contains(html, want) || strings.Contains(html, "/edit") {
			t.Fatalf("unexpected fragment: %q %v", html, err)
		}
		if calls := q.calls.Load(); calls != queries {
			t.Fatalf("expected %d render queries, got %d", queries, calls)
		}
	}
	check(1, "first version", 3)
	if _, err = db.Exec(ctx, "UPDATE messages SET body='edited version'"); err != nil {
		t.Fatal(err)
	}
	check(2, "edited version", 3)
	// One boost query and one booster preload serve any boost count.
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
	r := messageRenderer{db: q}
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
	r := messageRenderer{db: q, links: linkVerifier(nil)}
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
		t.Fatal("replay restored revoked visit", err)
	}
}

// A log position identifies the change reference, not a version of the
// article. A late subscriber must see the same state on either replica.
func TestMessageReplay(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, visits := roomViewers(t, 3)
	author, peer := chat.User{ID: 1}, chat.User{ID: 2}
	log := cable.Postgres{DB: db}
	head, err := log.Head(ctx, "messages:1")
	if err != nil {
		t.Fatal(err)
	}
	upload := &chat.Upload{Filename: "draft.txt", Data: []byte("draft attachment")}
	if err := author.ReviseMessage(ctx, db, 1, 1, chat.Post{Body: "original draft", File: upload}); err != nil {
		t.Fatal(err)
	}
	events, err := log.Read(ctx, "messages:1", head, 1)
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	event := events[0]
	replica := func() *messageRenderer { return &messageRenderer{db: db} }
	warm := replica()
	site := app{db: db}
	views := messageViews.Snapshot()
	check := func(want string) {
		t.Helper()
		current, err := replica().delivery(ctx, 1, event, visits[1])
		if err != nil || !strings.Contains(current, want) {
			t.Fatal(current, err)
		}
		got, err := warm.delivery(ctx, 1, event, visits[1])
		if err != nil || got != current {
			t.Errorf("warm replay %q, cold %q, error %v", got, current, err)
		}
		w := httptest.NewRecorder()
		response, err := site.timeline(httptest.NewRequestWithContext(ctx, "GET", "/rooms/1/messages", nil), views, &peer, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := web.Send(ctx, w, response); err != nil {
			t.Fatal(err)
		}
		if want != "draft.txt" {
			for _, stale := range []string{"draft.txt", "original draft", "/attachment"} {
				if strings.Contains(current, stale) || strings.Contains(w.Body.String(), stale) {
					t.Fatalf("stale %q after %s", stale, want)
				}
			}
		}
		if want == `action="remove"` {
			if w.Code != 204 || strings.Contains(current, "<article") {
				t.Fatal(w.Code, current)
			}
		} else if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Code, w.Body)
		}
	}
	check("draft.txt")
	q := messageRequest{roomRequest: roomRequest{user: &chat.User{ID: 3}, roomID: 1}, messageID: 1}
	file := func() (string, error) {
		w := httptest.NewRecorder()
		err := site.file(false)(w, httptest.NewRequestWithContext(ctx, "GET", "/rooms/1/messages/1/attachment", nil), q)
		return w.Body.String(), err
	}
	if data, err := file(); err != nil || data != "draft attachment" {
		t.Fatal(data, err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM memberships WHERE user_id=3"); err != nil {
		t.Fatal(err)
	}
	if data, err := file(); !errors.Is(err, pgx.ErrNoRows) || data != "" {
		t.Fatal("revoked download", data, err)
	}
	if html, err := warm.delivery(ctx, 1, event, visits[2]); !errors.Is(err, actioncable.ErrReject) || html != "" {
		t.Fatal("revoked replay", html, err)
	}
	if err := author.ReviseMessage(ctx, db, 1, 1, chat.Post{Body: "published", RemoveFile: true}); err != nil {
		t.Fatal(err)
	}
	check("published")
	if err := author.DeleteMessage(ctx, db, 1, 1); err != nil {
		t.Fatal(err)
	}
	check(`action="remove"`)
}

func TestConcurrentMessageDelivery(t *testing.T) {
	t.Parallel()
	db, visits := roomViewers(t, 128)
	ctx := t.Context()
	if _, err := db.Exec(ctx, "DELETE FROM sessions WHERE user_id % 2 = 0"); err != nil {
		t.Fatal(err)
	}
	r := messageRenderer{db: db}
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

type deliveryQueries struct {
	*countedQueries
	checks, viewers, lookups atomic.Int64
}

func (q *deliveryQueries) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(sql, "WITH ORDINALITY v(session_id"):
		q.checks.Add(1)
		q.viewers.Add(int64(len(args[0].([]int64))))
	case strings.Contains(sql, "'gid://campfire/User/'"):
		q.lookups.Add(1)
	}
	return q.countedQueries.Query(ctx, sql, args...)
}

func BenchmarkMessageDelivery(b *testing.B) {
	db, visits := roomViewers(b, 128)
	ctx := b.Context()
	links := linkVerifier(nil)
	token, err := links.SignURL("gid://campfire/User/1", time.Time{})
	if err != nil {
		b.Fatal(err)
	}
	for _, body := range []struct{ name, html, want string }{
		{"plain", "", "broadcast"},
		{"mention", `<p>broadcast <action-text-attachment sgid="` + token + `"></action-text-attachment></p>`, "@viewer"},
	} {
		if _, err := db.Exec(ctx, "UPDATE messages SET body_html=$1 WHERE id=1", body.html); err != nil {
			b.Fatal(err)
		}
		for _, n := range []int{1, 32, 128} {
			b.Run(body.name+"/"+fmt.Sprint(n), func(b *testing.B) {
				q := &deliveryQueries{countedQueries: &countedQueries{DB: db}}
				r := messageRenderer{db: q, links: links}
				event := cable.Message{Payload: []byte(`{"action":"append","id":1}`)}
				b.ReportAllocs()
				for b.Loop() {
					event.Position++
					var group sync.WaitGroup
					for _, v := range visits[:n] {
						group.Go(func() {
							html, err := r.delivery(ctx, 1, event, v)
							if err != nil || !strings.Contains(html, body.want) {
								b.Error("delivery failed", err)
							}
						})
					}
					group.Wait()
				}
				if q.viewers.Load() != int64(n*b.N) || (q.lookups.Load() > 0) != (body.name == "mention") {
					b.Fatal("incomplete query accounting")
				}
				b.ReportMetric(float64(q.calls.Load())/float64(b.N), "queries/broadcast")
				b.ReportMetric(float64(q.checks.Load())/float64(b.N), "checks/broadcast")
				b.ReportMetric(float64(q.lookups.Load())/float64(b.N), "lookups/broadcast")
			})
		}
	}
}

// Pause the first inline lookup after PostgreSQL took its snapshot.
// A replay of this same retained event must resolve the new roster.
type heldVisibility struct{ *heldQuery }

func (q heldVisibility) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "'gid://campfire/User/'") {
		return q.heldQuery.Query(ctx, sql, args...)
	}
	return q.DB.Query(ctx, sql, args...)
}

func TestReplayDuringVisibilityLookup(t *testing.T) {
	t.Parallel()
	db, visits := roomViewers(t, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	links := linkVerifier(nil)
	token, err := links.SignURL("gid://campfire/User/1", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "UPDATE messages SET body_html=$1 WHERE id=1", `<p><action-text-attachment sgid="`+token+`"></action-text-attachment></p>`)
	if err != nil {
		t.Fatal(err)
	}
	q := heldVisibility{&heldQuery{DB: db, started: make(chan struct{}), release: make(chan struct{})}}
	r := messageRenderer{db: q, links: links}
	event := cable.Message{Position: 2, Payload: []byte(`{"action":"replace","id":1}`)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		html, err := r.delivery(ctx, 1, event, visits[1])
		if err != nil || !strings.Contains(html, "@viewer") {
			t.Errorf("initial delivery lost its snapshot: %v", err)
		}
	}()
	defer func() { close(q.release); <-done }()
	select {
	case <-q.started:
	case <-done:
		t.Fatal("missing inline query")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err = db.Exec(ctx, "DELETE FROM memberships WHERE user_id=1")
	if err != nil {
		t.Fatal(err)
	}
	html, err := r.delivery(ctx, 1, event, visits[1])
	if err != nil || !strings.Contains(html, chat.Unavailable) || strings.Contains(html, "@viewer") {
		t.Fatal("replay inherited earlier visibility", err)
	}
}
