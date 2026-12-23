package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestUnreadTransitions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	visit, err := Enter(ctx, events.Store{DB: records}, token, 1)
	if err != nil {
		t.Fatal(err)
	}
	var until int64
	if err := db.QueryRowContext(ctx, "SELECT present_until FROM visits WHERE id=?", visit.ID).Scan(&until); err != nil {
		t.Fatal(err)
	}
	log := cable.Log{DB: records}
	head := func() int64 {
		t.Helper()
		n, err := log.Head(ctx, DirectoryTopic(1))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	run := testcases.Expect(t, 2*4*2*2*3)
	for _, kind := range []string{Open, Direct} {
		for _, mode := range []string{"invisible", "nothing", "mentions", "everything"} {
			for _, sender := range []int64{1, 2} {
				for _, behind := range []bool{false, true} {
					for _, offset := range []int64{-1, 0, 1} {
						run(fmt.Sprintf("%s/%s/%d/%t/%d", kind, mode, sender, behind, offset), func(t *testing.T) {
							if _, err := db.ExecContext(ctx, "UPDATE rooms SET type=?", kind); err != nil {
								t.Fatal(err)
							}
							if _, err := db.ExecContext(ctx, "UPDATE memberships SET unread_at=CASE WHEN ? THEN 7 END, involvement=? WHERE user_id=1", behind, mode); err != nil {
								t.Fatal(err)
							}
							before := head()
							m := Message{CreatorID: sender, RoomID: 1, CreatedAt: until + offset}
							if err := records.Transaction(ctx, func(tx record.Tx) error { return m.markUnread(ctx, events.Write{Tx: tx}, kind == Direct) }); err != nil {
								t.Fatal(err)
							}
							want := sql.NullInt64{Valid: behind}
							if behind {
								want.Int64 = 7
							}
							if sender == 2 && offset > 0 && mode != "invisible" && (!behind || kind == Direct) {
								want = sql.NullInt64{Int64: m.CreatedAt, Valid: true}
								before++
							} else if kind == Direct && offset <= 0 && mode != "invisible" {
								before++
							}
							var got sql.NullInt64
							if err := db.QueryRowContext(ctx, "SELECT unread_at FROM memberships WHERE user_id=1").Scan(&got); err != nil {
								t.Fatal(err)
							}
							if got != want || head() != before {
								t.Fatalf("unread %v, head %d, want %v and %d", got, head(), want, before)
							}
						})
					}
				}
			}
		}
	}
}

func TestPresence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	enter := func() Visit {
		t.Helper()
		v, err := Enter(ctx, store, token, 1)
		check(err)
		return v
	}
	unread := func(want bool) {
		t.Helper()
		m, err := Memberships.Find(ctx, records, 1, 1)
		check(err)
		if (m.UnreadAt != nil) != want {
			t.Fatalf("unread %v, want %t", m.UnreadAt, want)
		}
	}
	post := func() {
		t.Helper()
		_, err := (Draft{Body: "hello"}).Publish(ctx, store, 1, 2, func(Post) ([]byte, error) { return []byte("hello"), nil })
		check(err)
	}
	first, second := enter(), enter()
	check(first.Absent(ctx, records))
	check(first.Leave(ctx, records))
	post()
	unread(false)
	check(second.Absent(ctx, records))
	fault := errors.New("render failed")
	log := cable.Log{DB: records}
	before, err := log.Head(ctx, DirectoryTopic(1))
	check(err)
	_, err = (Draft{Body: "fail"}).Publish(ctx, store, 1, 2, func(Post) ([]byte, error) { return nil, fault })
	if !errors.Is(err, fault) {
		t.Fatal(err)
	}
	unread(false)
	after, err := log.Head(ctx, DirectoryTopic(1))
	check(err)
	if before != after {
		t.Fatal("broadcast survived rollback")
	}
	post()
	unread(true)
	check(second.Present(ctx, store))
	unread(false)
	_, err = db.ExecContext(t.Context(), "UPDATE visits SET present_until=0")
	check(err)
	post()
	unread(true)
	check(second.Refresh(ctx, records))
	unread(true)
	check(second.Present(ctx, store))
	unread(false)
	_, err = db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1; INSERT INTO memberships(room_id,user_id) VALUES(1,1)")
	check(err)
	for _, renewErr := range []error{second.Present(ctx, store), second.Refresh(ctx, records)} {
		if !errors.Is(renewErr, sql.ErrNoRows) {
			t.Fatal("revived an old subscription", renewErr)
		}
	}
	check(second.Leave(ctx, records))
	third := enter()
	_, err = db.ExecContext(t.Context(), "UPDATE sessions SET expires_at=?", time.Now().Unix()-1)
	check(err)
	if refreshErr := third.Refresh(ctx, records); !errors.Is(refreshErr, sql.ErrNoRows) {
		t.Fatal("refreshed expired session", refreshErr)
	}
	post()
	unread(true)
	_, err = db.ExecContext(t.Context(), "DELETE FROM sessions")
	check(err)
	if ok, err := Visits.Exists(ctx, records); err != nil || ok {
		t.Fatal("visit survived logout", ok, err)
	}
}

func TestSidebarOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	create := func(change RoomChange) int64 {
		t.Helper()
		room, err := change.Save(ctx, store, 1, 0)
		if err != nil || room.UpdatedAt == 0 {
			t.Fatalf("create room %q: timestamp %d, %v", change.Name, room.UpdatedAt, err)
		}
		return room.ID
	}
	shared := create(RoomChange{Type: Open, Name: "aardvark"})
	pair := create(RoomChange{Type: Direct, Users: []int64{2}})
	self := create(RoomChange{Type: Direct})
	check := func(first, second int64, unread bool) {
		t.Helper()
		rows, err := Directory(ctx, records, 1)
		if err != nil || len(rows) != 4 || rows[0].ID != first || rows[1].ID != second || rows[2].ID != shared || rows[3].ID != 1 {
			t.Fatalf("want %d %d %d 1, got %v (%v)", first, second, shared, rows, err)
		}
		for _, r := range rows {
			if r.Unread != (unread && r.ID == pair) {
				t.Fatalf("unexpected unread state %+v", r)
			}
		}
	}
	// Set exact prior times so the test never depends on clock resolution.
	backdate := func() {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), "UPDATE rooms SET updated_at=id"); err != nil {
			t.Fatal(err)
		}
	}
	backdate()
	check(self, pair, false)
	var ref MessageRef
	render := func(p Post) ([]byte, error) {
		ref = MessageRef{Room: pair, Viewer: accounts.Viewer{UserID: 2}, ID: p.ID}
		return []byte("post"), nil
	}
	for range 2 {
		backdate()
		if _, err := (Draft{Body: "Hello"}).Publish(ctx, store, pair, 2, render); err != nil {
			t.Fatal(err)
		}
		check(pair, self, true)
	}
	backdate()
	if _, err := ref.Update(ctx, store, Draft{Body: "Edited"}, render); err != nil {
		t.Fatal(err)
	}
	check(pair, self, true)
	target := BoostTarget{MessageID: ref.ID, Viewer: 1}
	reaction := func(Reaction) ([]byte, error) { return []byte("boost"), nil }
	backdate()
	boost, err := target.Add(ctx, store, "Thanks", reaction)
	if err != nil {
		t.Fatal(err)
	}
	check(pair, self, true)
	backdate()
	if err := target.Remove(ctx, store, boost.ID, reaction); err != nil {
		t.Fatal(err)
	}
	check(pair, self, true)
	backdate()
	if _, err := ref.Destroy(ctx, store, renderRemoval); err != nil {
		t.Fatal(err)
	}
	check(pair, self, true)
}

func TestUnreadAfterReadInSameSecond(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
		db, token := freshPresenceDB(t)
		records := sqlite.Wrap(db)
		store := events.Store{DB: records}
		ctx := t.Context()
		check := func(want bool) {
			t.Helper()
			sidebar, err := SidebarFor(ctx, records, 1)
			if err != nil || len(sidebar.Shared) != 1 || sidebar.Shared[0].Unread != want {
				t.Fatalf("want unread %t, got %v (%v)", want, sidebar.Shared, err)
			}
		}
		post := func() {
			t.Helper()
			_, err := (Draft{Body: "hello"}).Publish(ctx, store, 1, 2, func(Post) ([]byte, error) { return []byte("hello"), nil })
			if err != nil {
				t.Fatal(err)
			}
			check(true)
		}
		post()
		time.Sleep(100 * time.Millisecond)
		visit, err := Enter(ctx, store, token, 1)
		if err != nil {
			t.Fatal(err)
		}
		check(false)
		if absentErr := visit.Absent(ctx, records); absentErr != nil {
			t.Fatal(absentErr)
		}
		time.Sleep(200 * time.Millisecond)
		post()
		events, err := (cable.Log{DB: records}).Read(ctx, DirectoryTopic(1), 0, 4)
		if err != nil || len(events) != 3 || string(events[0].Payload) != "refresh" || string(events[2].Payload) != "refresh" {
			t.Fatalf("expected two refreshes around a read, got %v (%v)", events, err)
		}
		var read struct{ At float64 }
		if err := json.Unmarshal(events[1].Payload, &read); err != nil || read.At != float64(time.Now().Unix())+0.1 {
			t.Fatalf("lost fractional read time: %s (%v)", events[1].Payload, err)
		}
	})
}

func TestRoomRead(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	log := cable.Log{DB: records}
	visit, err := Enter(ctx, store, token, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(t.Context(), `UPDATE memberships SET unread_at=7 WHERE user_id=1;
 CREATE TRIGGER reject_read BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END`); execErr != nil {
		t.Fatal(execErr)
	}
	if presentErr := visit.Present(ctx, store); presentErr == nil {
		t.Fatal("read survived failed broadcast")
	}
	if _, execErr := db.ExecContext(t.Context(), "DROP TRIGGER reject_read"); execErr != nil {
		t.Fatal(execErr)
	}
	if presentErr := visit.Present(ctx, store); presentErr != nil {
		t.Fatal(presentErr)
	}
	if refreshErr := visit.Refresh(ctx, records); refreshErr != nil {
		t.Fatal(refreshErr)
	}
	events, err := log.Read(ctx, DirectoryTopic(1), 0, 3)
	if err != nil || len(events) != 2 {
		t.Fatalf("expected two reads and no heartbeat: %v %v", events, err)
	}
	for i, event := range events {
		var read struct {
			Room    int64 `json:"room_id"`
			At      float64
			Refresh bool
		}
		if err := json.Unmarshal(event.Payload, &read); err != nil || read.Room != 1 || read.At <= 0 || read.Refresh != (i == 1) {
			t.Fatalf("read %d: %s %v", i, event.Payload, err)
		}
	}
	if n, err := log.Head(ctx, DirectoryTopic(2)); err != nil || n != 0 {
		t.Fatalf("other user's stream %d: %v", n, err)
	}
}

func TestMembershipRevocation(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	sub, err := accounts.RemoteUser(2).Subscribe(ctx, &cable.Listener{Source: cable.Log{DB: records}})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	edit := RoomChange{Type: Closed, Name: "Private", Users: []int64{1}}
	if _, saveErr := edit.Save(ctx, events.Store{DB: records}, 1, 1); saveErr != nil {
		t.Fatal(saveErr)
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	msg, err := sub.Next(wait)
	if err != nil || string(msg.Payload) != `{"type":"disconnect","reconnect":true}` {
		t.Fatal(msg, err)
	}
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_cable_messages").Scan(&count); err != nil || count != 3 {
		t.Fatalf("want two directory refreshes and one reconnect, got %d messages: %v", count, err)
	}
}

func TestConcurrentVisits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(3)
	stale, err := Enter(ctx, store, token, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE visits SET present_until=0"); err != nil {
		t.Fatal(err)
	}
	together := func(fn func(i int) error) {
		t.Helper()
		actors := sim.Actors{Do: func(_ context.Context, step sim.Step) error { return fn(step.Actor) }}
		if err := actors.Replay(ctx, 2, 1); err != nil {
			t.Fatal(err)
		}
	}
	var tabs [2]Visit
	together(func(i int) error {
		v, err := Enter(ctx, store, token, 1)
		tabs[i] = v
		return err
	})
	active := func(want int64) {
		t.Helper()
		n, err := Visits.Where(Visits.PresentUntil.Gte(time.Now().UnixMicro())).Count(ctx, records)
		if err != nil || n != want {
			t.Fatalf("active visits %d, want %d: %v", n, want, err)
		}
	}
	active(2)
	if err := stale.Refresh(ctx, records); err != nil {
		t.Fatal(err)
	}
	active(3)
	if err := stale.Leave(ctx, records); err != nil {
		t.Fatal(err)
	}
	active(2)
	together(func(i int) error { return tabs[i].Leave(ctx, records) })
	active(0)
}

func TestSessionBoundaryForUnreadAndPush(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
		ctx := t.Context()
		db, token := freshPresenceDB(t)
		records := sqlite.Wrap(db)
		store := events.Store{DB: records}
		visit, err := Enter(ctx, store, token, 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,'one','key','auth','agent',1,1);
 UPDATE memberships SET involvement='everything' WHERE user_id=1`); err != nil {
			t.Fatal(err)
		}
		check := func(unread bool, devicesWanted int) {
			t.Helper()
			m := Message{CreatorID: 2, RoomID: 1, CreatedAt: time.Now().UnixMicro()}
			if err := records.Transaction(ctx, func(tx record.Tx) error { return m.markUnread(ctx, events.Write{Tx: tx}, false) }); err != nil {
				t.Fatal(err)
			}
			member, err := Memberships.Find(ctx, records, 1, 1)
			if err != nil || (member.UnreadAt != nil) != unread {
				t.Fatalf("at %v unread=%t, want %t (%v)", time.Now(), member.UnreadAt != nil, unread, err)
			}
			devices, err := m.destinations(ctx, records, pushCursor{}, nil)
			if err != nil || len(devices) != devicesWanted {
				t.Fatalf("at %v got %d devices, want %d (%v)", time.Now(), len(devices), devicesWanted, err)
			}
		}
		// A heartbeat extends presence without acknowledging an unread post.
		// Only an explicit return to the room acknowledges it.
		time.Sleep(60 * time.Second)
		check(false, 0)
		time.Sleep(time.Microsecond)
		check(true, 1)
		if err := visit.Refresh(ctx, records); err != nil {
			t.Fatal(err)
		}
		time.Sleep(60 * time.Second)
		check(true, 0)
		time.Sleep(time.Microsecond)
		check(true, 1)
		if err := visit.Present(ctx, store); err != nil {
			t.Fatal(err)
		}

		// Session expiry overrides a still-live visit.
		expires := time.Now().Truncate(time.Second).Add(time.Second)
		if _, err := db.ExecContext(t.Context(), "UPDATE sessions SET expires_at=?", expires.Unix()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(expires) - time.Microsecond)
		check(false, 0)
		time.Sleep(time.Microsecond)
		check(true, 1)
	})
}

func TestRoomPresenceRequiresMatchingSessionOwner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	v, err := Enter(ctx, events.Store{DB: records}, token, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Both foreign keys are valid separately, but the session belongs to Ada.
	if _, err := db.ExecContext(t.Context(), "UPDATE visits SET user_id=2 WHERE id=?", v.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := RoomPresences.Count(ctx, records); err != nil || n != 0 {
		t.Fatalf("presence from another member's session: %d (%v)", n, err)
	}
}
