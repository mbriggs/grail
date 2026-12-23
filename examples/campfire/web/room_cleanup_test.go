package web_test

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestRoomCleanupDependentFailure(t *testing.T) {
	t.Parallel()
	db, admin, _, _ := roomActors(t)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at)
 VALUES(1,1,'first','first',1),(1,1,'second','second',2);
 INSERT INTO boosts(message_id,booster_id,content,created_at) SELECT id,1,'yes',1 FROM messages;
 CREATE TABLE retained_boosts(boost_id INTEGER REFERENCES boosts(id));
 INSERT INTO retained_boosts SELECT max(id) FROM boosts`); err != nil {
		t.Fatal(err)
	}
	token := admin.GetToken("/rooms/1")
	response := admin.Post("/rooms/1", url.Values{"_method": {"DELETE"}, "authenticity_token": {token}}, 302)
	id := response.Header().Get("X-Request-ID")
	var attempts []string
	worker := job.WithObserver(t.Context(), func(ctx context.Context, event job.Event) {
		if event.Kind == job.Started {
			attempts = append(attempts, job.CurrentEnvironment(ctx).RequestID)
		}
	})
	poll, registerErr := chat.RoomCleanup(sqlite.Wrap(db))
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	var constraint interface{ Code() int }
	const foreignKey = 787 // SQLITE_CONSTRAINT_FOREIGNKEY
	if ok, err := poll(worker); !ok || !errors.As(err, &constraint) || constraint.Code() != foreignKey {
		t.Fatalf("expected blocked cascade, got %v %v", ok, err)
	}
	// Once deletes one message at a time. The first delete commits, but
	// the restriction on the second boost must preserve its parent.
	check := func(want int) {
		t.Helper()
		var rooms, messages, boosts, jobs, members int
		if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM rooms WHERE id=1 AND type='Rooms::Closed'),
 (SELECT count(*) FROM messages),(SELECT count(*) FROM boosts),
 (SELECT count(*) FROM grail_jobs_pending WHERE queue='rooms.destroy'),
 (SELECT count(*) FROM memberships WHERE room_id=1)`).Scan(&rooms, &messages, &boosts, &jobs, &members); err != nil {
			t.Fatal(err)
		}
		if rooms != want || messages != want || boosts != want || jobs != want || members != 0 {
			t.Fatalf("rooms %d messages %d boosts %d jobs %d memberships %d", rooms, messages, boosts, jobs, members)
		}
	}
	check(1)
	if _, err := db.ExecContext(t.Context(), "DELETE FROM retained_boosts"); err != nil {
		t.Fatal(err)
	}
	var retries int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_jobs_pending WHERE queue='rooms.destroy' AND attempts=1 AND last_error IS NOT NULL").Scan(&retries); err != nil || retries != 1 {
		t.Fatalf("%d recorded failures, want 1: %v", retries, err)
	}
	if n := jobtest.MakeDue(t, sqlite.Wrap(db), "rooms.destroy"); n != 1 {
		t.Fatalf("expected one retry, got %d", n)
	}
	if ok, err := poll(worker); !ok || err != nil {
		t.Fatal(ok, err)
	}
	check(0)
	if id == "" || !slices.Equal(attempts, []string{id, id}) {
		t.Fatalf("request %q reached attempts %q", id, attempts)
	}
}
