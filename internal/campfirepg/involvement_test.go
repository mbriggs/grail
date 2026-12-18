package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
)

// PostgreSQL orders committed notifications. A marker after each operation
// distinguishes a silent transition from a slow listener without sleeping.
func roomNotifications(t *testing.T, db *pgxpool.Pool) func(*testing.T, ...string) {
	t.Helper()
	listener, err := db.Acquire(t.Context())
	check(t, err)
	t.Cleanup(listener.Release)
	_, err = listener.Exec(t.Context(), "LISTEN "+cable.Channel)
	check(t, err)
	return func(t *testing.T, want ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		check(t, cable.Publish(ctx, db, "barrier"))
		var got []string
		for {
			n, err := listener.Conn().WaitForNotification(ctx)
			check(t, err)
			if n.Payload == "barrier" {
				break
			}
			if strings.HasPrefix(n.Payload, "rooms:") {
				got = append(got, n.Payload)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("notifications %v want %v", got, want)
		}
	}
}

func TestRoomInvolvement(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 4*4+2*2)
	db := database(t)
	admin, join := installed(t, db)
	member := newBrowser(web.Routes(db))
	expect(t, member.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[name]", "Bea")
	data.Set("user[email_address]", "bea@example.org")
	expect(t, member.request(join, data, nil), 302, "/")
	expect(t, member.request("/rooms/1", nil, nil), 200, "")
	expect(t, admin.request("/rooms/directs", url.Values{"user_ids[]": {"2"}}, nil), 302, "/rooms/2")
	expect(t, admin.request("/rooms/closeds", url.Values{"room[name]": {"Private"}, "user_ids[]": {"1"}}, nil), 302, "/rooms/3")
	notifications := roomNotifications(t, db)
	change := func(value string) url.Values {
		return url.Values{"_method": {"PUT"}, "involvement": {value}, "user_id": {"1"}}
	}
	expect(t, member.request("/rooms/3/involvement", nil, nil), 404, "")
	expect(t, member.request("/rooms/3/involvement", change("nothing"), nil), 404, "")
	expect(t, member.request("/rooms/2/involvement", change("invisible"), nil), 422, "")
	expect(t, member.request("/rooms/1/involvement", change("bogus"), nil), 422, "")
	for _, values := range [][]string{{"invisible", "mentions"}, nil, {"mentions", "invisible"}, {"nothing", "nothing"}, {"bad\x00"}, {"bad\xff"}} {
		form := url.Values{"_method": {"PUT"}, "involvement": values}
		expect(t, member.request("/rooms/1/involvement?involvement=nothing", form, nil), 400, "")
		expect(t, member.request("/rooms/1/involvement", form, []byte("unused")), 400, "")
	}
	initial, err := (chat.User{ID: 2}).RoomInvolvement(t.Context(), db, 1)
	check(t, err)
	if initial.Involvement != "mentions" {
		t.Fatal("invalid choice changed notification preference", initial.Involvement)
	}
	notifications(t)
	for _, tc := range []struct {
		id     int64
		states []string
	}{
		{1, []string{"mentions", "everything", "nothing", "invisible"}},
		{2, []string{"everything", "nothing"}},
	} {
		path := fmt.Sprintf("/rooms/%d/involvement", tc.id)
		for _, from := range tc.states {
			for _, to := range tc.states {
				runCase(fmt.Sprintf("%d/%s/%s", tc.id, from, to), func(t *testing.T) {
					_, err := db.Exec(t.Context(), "UPDATE memberships SET involvement=$1 WHERE room_id=$2 AND user_id=2", from, tc.id)
					check(t, err)
					expect(t, member.request(path, change(to), nil), 302, path)
					response := member.request(path, nil, nil)
					expect(t, response, 200, "")
					if !strings.Contains(response.Body.String(), `value="`+to+`" selected`) {
						t.Fatal("wrong current setting")
					}
					if (from == "invisible") != (to == "invisible") {
						notifications(t, "rooms:2")
					} else {
						notifications(t)
					}
					res := member.request("/rooms/1", nil, nil)
					expect(t, res, 200, "")
					if tc.id == 1 && strings.Contains(res.Body.String(), `href="/rooms/1"`) == (to == "invisible") {
						t.Fatal("wrong sidebar visibility")
					}
				})
			}
		}
	}
	first, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(1), chat.Memberships.RoomID.Eq(1)).Sole(t.Context(), db)
	check(t, err)
	if first.Involvement != "mentions" {
		t.Fatal("changed a different user's preference", first.Involvement)
	}
}

func TestInvolvementCommit(t *testing.T) {
	t.Parallel()
	db := database(t)
	installed(t, db)
	notifications := roomNotifications(t, db)
	ctx := t.Context()
	user := chat.User{ID: 1}
	rollback := errors.New("cancel preference change")
	err := record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		if err := user.SetInvolvement(ctx, tx, 1, "invisible"); err != nil {
			return err
		}
		notifications(t)
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	notifications(t)
	m, err := user.RoomInvolvement(ctx, db, 1)
	check(t, err)
	if m.Involvement != "mentions" {
		t.Fatal("rolled back preference was persisted")
	}
	// Two tabs hiding the same room produce one visibility transition.
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() { <-start; results <- user.SetInvolvement(ctx, db, 1, "invisible") }()
	}
	close(start)
	for range 2 {
		check(t, <-results)
	}
	notifications(t, "rooms:1")
}

func TestInvolvementSnapshot(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	member, _ := installed(t, db)
	notifications := roomNotifications(t, db)
	// A synthetic change from shared to direct makes the second snapshot
	// observable in the choice list. The app never converts a room this way.
	var changed int64
	q := traceRequest(t, db, member, 2, func() {
		tag, err := db.Exec(ctx, `WITH removed AS (
 DELETE FROM memberships WHERE room_id=1 AND user_id=1 RETURNING room_id)
 UPDATE rooms SET kind='direct' WHERE id IN(SELECT room_id FROM removed)`)
		check(t, err)
		changed = tag.RowsAffected()
	})
	const path = "/rooms/1/involvement"
	response := member.request(path, nil, nil)
	expect(t, response, 200, "")
	if changed != 1 {
		t.Fatal("missed membership removal")
	}
	if !strings.Contains(response.Body.String(), `value="mentions" selected`) || !strings.Contains(response.Body.String(), `value="invisible"`) {
		t.Fatalf("old membership displayed with later room choices after %d statements", q.count)
	}
	if q.count != 2 {
		t.Fatalf("authentication and settings used %d statements", q.count)
	}
	notifications(t, "rooms:1")
	expect(t, member.request(path, url.Values{"_method": {"PUT"}, "involvement": {"nothing"}}, nil), 404, "")
	expect(t, member.request(path, nil, nil), 404, "")
	notifications(t)
}
