package web_test

import (
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestInvolvement(t *testing.T) {
	t.Setenv("VAPID_PUBLIC_KEY", "")
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	s := webtest.New(t, app, "http://campfire.example")
	// Authenticate before resolving the room in either the path or the mentions query.
	roomRequests := []string{
		"/rooms/bad/involvement", "/rooms/bad/messages",
		"/rooms/bad/messages/1/attachment", "/autocompletable/users?room_id=bad",
	}
	for _, path := range roomRequests {
		s.Get(path, 302)
	}
	s.SetSession(controllers.SessionCookie, signInForTest(t, db))
	const path = "/rooms/1/involvement"
	exec := func(sql string) {
		t.Helper()
		if _, execErr := db.ExecContext(ctx, sql); execErr != nil {
			t.Fatal(execErr)
		}
	}
	head := func(id int64) int64 {
		t.Helper()
		n, headErr := (cable.Log{DB: records}).Head(ctx, chat.DirectoryTopic(id))
		if headErr != nil {
			t.Fatal(headErr)
		}
		return n
	}
	exec("INSERT INTO memberships(room_id,user_id) VALUES(1,2)")
	token := s.GetToken(path)
	for _, path := range roomRequests {
		s.Get(path, 404)
	}
	post := func(want int, values ...string) {
		t.Helper()
		w := s.Post(path, url.Values{"_method": {"PUT"}, "authenticity_token": {token}, "involvement": values}, want)
		if want == 303 && w.Header().Get("Location") != path {
			t.Fatal(w.Header())
		}
	}
	for _, values := range [][]string{nil, {"nothing", "everything"}, {"nothing", "nothing"}, {"bad\x00"}, {"bad\xff"}} {
		post(400, values...)
	}
	s.Do(webtest.Multipart(t, path, url.Values{"_method": {"PUT"}, "authenticity_token": {token}, "involvement": {"nothing"}}, webtest.File{Field: "other", Name: "a", Data: []byte("x")}), 400)
	post(422, "all")
	admin, member := head(1), head(2)
	exec("CREATE TRIGGER fail_refresh BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END")
	post(500, "invisible")
	row, err := chat.Memberships.Find(ctx, records, 1, 2)
	if err != nil || row.Involvement != "mentions" || head(2) != member {
		t.Fatal("visibility escaped rollback", row, err)
	}
	exec("DROP TRIGGER fail_refresh")
	run := testcases.Expect(t, 4*4+2*2)
	for _, group := range []struct {
		kind  string
		modes []string
	}{
		{chat.Open, []string{"mentions", "everything", "nothing", "invisible"}},
		{chat.Direct, []string{"everything", "nothing"}},
	} {
		if _, err := db.ExecContext(ctx, "UPDATE rooms SET type=?", group.kind); err != nil {
			t.Fatal(err)
		}
		for _, from := range group.modes {
			for n, to := range group.modes {
				run(group.kind+"/"+from+"/"+to, func(t *testing.T) {
					if _, err := db.ExecContext(ctx, "UPDATE memberships SET involvement=? WHERE user_id=2", from); err != nil {
						t.Fatal(err)
					}
					post(303, to)
					post(303, to)
					if (from == "invisible") != (to == "invisible") {
						member++
					}
					row, err := chat.Memberships.Find(ctx, records, 1, 2)
					if err != nil || row.Involvement != to || head(2) != member || head(1) != admin {
						t.Fatal(to, err, row, head(2), member)
					}
					next := group.modes[(n+1)%len(group.modes)]
					for _, target := range []string{path, "/rooms/1"} {
						page := s.Get(target, 200).Body.String()
						if !strings.Contains(page, `name="involvement" value="`+next+`"`) {
							t.Fatalf("%s missing next bell setting %q", target, next)
						}
					}
					sidebar := s.Get("/users/me/sidebar", 200).Body.String()
					if strings.Contains(sidebar, `href="/rooms/1"`) == (to == "invisible") {
						t.Fatal(sidebar)
					}
				})
			}
		}
	}
	post(422, "invisible")
	post(422, "mentions")
	exec("DELETE FROM memberships WHERE user_id=2")
	s.Get(path, 404)
	post(404, "everything")
}

func TestInvolvementRace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(2)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	log := cable.Log{DB: records}
	topic := chat.DirectoryTopic(1)
	before, err := log.Head(ctx, topic)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- chat.ChangeInvolvement(ctx, store, 1, 1, "invisible")
		}()
	}
	close(start)
	for range 2 {
		if resultsErr := <-results; resultsErr != nil {
			t.Error(resultsErr)
		}
	}
	if after, headErr := log.Head(ctx, topic); headErr != nil || after != before+1 {
		t.Fatal(before, after, headErr)
	}
	// A settings page may still be open after access was revoked.
	settings, err := chat.RoomInvolvement(ctx, records, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM memberships; UPDATE rooms SET type='Rooms::Direct'"); err != nil {
		t.Fatal(err)
	}
	if settings.Next() != "mentions" {
		t.Fatal("mixed room and membership snapshots")
	}
	if err := chat.ChangeInvolvement(ctx, store, 1, 1, settings.Next()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if after, err := log.Head(ctx, topic); err != nil || after != before+1 {
		t.Fatal(before, after, err)
	}
}

func TestBrowserProfileMemberships(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Setenv("VAPID_PUBLIC_KEY", "")
	db, admin, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx := t.Context()
	direct, err := (chat.RoomChange{Type: chat.Direct, Users: []int64{2}}).Save(ctx, store, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.ChangeInvolvement(ctx, store, 1, 2, "invisible"); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "memberships", admin)
	for _, tc := range []struct {
		want       string
		room, user int64
	}{
		{room: 1, user: 1, want: "invisible"}, {room: 2, user: 1, want: "mentions"}, {room: direct.ID, user: 1, want: "nothing"},
		{room: 1, user: 2, want: "mentions"}, {room: 2, user: 2, want: "mentions"}, {room: direct.ID, user: 2, want: "everything"},
	} {
		got, err := chat.RoomInvolvement(ctx, records, tc.user, tc.room)
		if err != nil || got.Mode != tc.want {
			t.Errorf("%+v: %+v, %v", tc, got, err)
		}
	}
}
