package web

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/internal/testdb"
)

// Measure authentication, registration, two independent visits and teardown.
// Leave WebSocket framing and streaming out of the setup measurement.
func BenchmarkCableSetup(b *testing.B) {
	db := testdb.Postgres(b, os.DirFS("../db/migrate"))
	ctx := b.Context()
	_, err := db.Exec(ctx, `
 INSERT INTO users(name,email_address,password_digest) VALUES('Ada','ada@example.org','fixture');
 INSERT INTO rooms(creator_id,name,kind) VALUES(1,'Team','closed'),(1,'News','closed');
 INSERT INTO memberships(room_id,user_id) VALUES(1,1),(2,1);`)
	if err != nil {
		b.Fatal(err)
	}
	_, err = db.Exec(ctx, "INSERT INTO sessions(user_id,token_digest,user_agent,ip_address) VALUES (1,$1,'agent','local')", fmt.Sprintf("%x", sha256.Sum256([]byte("fixture"))))
	if err != nil {
		b.Fatal(err)
	}
	a := app{db: db, cable: &cable.Hub{}, remote: cable.Stream{Source: cable.Postgres{DB: db}}.Shared()}
	req := httptest.NewRequestWithContext(ctx, "GET", "http://localhost/cable", nil)
	req.AddCookie(&http.Cookie{Name: "session_token", Value: "fixture"})
	b.ReportAllocs()
	for b.Loop() {
		conn, err := a.connectCable(req)
		if err != nil {
			b.Fatal(err)
		}
		subscribe := conn.Channels["RoomChannel"]
		one, err := subscribe(ctx, []byte(`{"room_id":1}`))
		if err != nil {
			b.Fatal(err)
		}
		two, err := subscribe(ctx, []byte(`{"room_id":2}`))
		if err != nil {
			b.Fatal(err)
		}
		two.Close()
		one.Close()
		conn.Remote.Close()
	}
}

// The periodic authorization check must still run if a wakeup is lost.
// Rejection takes precedence over a change or a typing expiry notification.
func TestWatchVisit(t *testing.T) {
	for _, tc := range []struct {
		name           string
		typing, notify bool
	}{
		{"idle", false, false}, {"typing", true, false}, {"roster", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				changes := make(chan struct{}, 1)
				checks, updates := 0, 0
				check := func(context.Context) error {
					checks++
					if checks == 2 {
						return actioncable.ErrReject
					}
					return nil
				}
				update := func(context.Context, actioncable.Transmit) error { updates++; return nil }
				var tick actioncable.Stream
				if tc.typing {
					tick = update
				}
				watch := watchVisit(changes, check, update, tick)
				done := make(chan error, 1)
				go func() { done <- watch(t.Context(), nil) }()
				advance := func() {
					if tc.notify {
						changes <- struct{}{}
					} else {
						time.Sleep(20 * time.Second)
					}
					synctest.Wait()
				}
				synctest.Wait()
				advance()
				advance()
				want := 0
				if tc.typing || tc.notify {
					want = 1
				}
				select {
				case err := <-done:
					if err != actioncable.ErrReject || checks != 2 || updates != want {
						t.Fatal(err, checks, updates)
					}
				default:
					t.Fatal("revoked visit kept listening")
				}
			})
		})
	}
}

// Simulate a missed disconnect. A socket with no active subscriptions
// still checks the session and account on its own heartbeat.
func TestCableSessionCheck(t *testing.T) {
	t.Parallel()
	db, _ := roomViewers(t, 0)
	ctx := t.Context()
	for i, stmt := range []string{"DELETE FROM sessions WHERE id=$1", "UPDATE users SET status='deactivated' WHERE id=$1"} {
		id := int64(i + 1)
		c := applicationConnection{app: &app{db: db}, session: chat.Session{ID: id, UserID: id}}
		if err := c.check(ctx); err != nil {
			t.Fatal(err)
		}
		last := c.checked
		if _, err := db.Exec(ctx, stmt, id); err != nil {
			t.Fatal(err)
		}
		if err := c.check(ctx); err != nil || c.checked != last {
			t.Fatal("unexpected early check", err)
		}
		if err := c.activeSession(ctx); err != actioncable.ErrUnauthorized {
			t.Fatal("sidebar missed revocation", err)
		}
		c.checked = last.Add(-time.Minute)
		if err := c.check(ctx); err != actioncable.ErrUnauthorized {
			t.Fatal("heartbeat missed revocation", err)
		}
	}
}
