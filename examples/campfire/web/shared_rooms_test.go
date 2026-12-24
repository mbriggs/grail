package web_test

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func staleRoom(t *testing.T, client *webtest.Session, path string) {
	t.Helper()
	res := client.Get(path, 302)
	if res.Header().Get("Location") != "/" || strings.Contains(res.Body.String(), "<article") {
		t.Fatalf("%s exposed a room instead of redirecting home", path)
	}
	for _, cookie := range res.Result().Cookies() {
		if cookie.Name == "last_room" {
			t.Fatalf("%s replaced the last accessible room", path)
		}
	}
}

func TestStaleRoomLinks(t *testing.T) {
	t.Parallel()
	db, _, member := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, member)
	client.Get("/rooms/1", 200)
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=2 AND room_id=2"); err != nil {
		t.Fatal(err)
	}
	const alert = "Room not found or inaccessible"
	for _, id := range []string{"2", "999", "missing"} {
		for _, suffix := range []string{"", "/@42"} {
			path := "/rooms/" + id + suffix
			staleRoom(t, client, path)
			if next := client.Get("/", 302).Header().Get("Location"); next != "/rooms/1" {
				t.Fatalf("%s returned to %s", path, next)
			}
			for _, want := range []bool{true, false} {
				if strings.Contains(client.Get("/rooms/1", 200).Body.String(), alert) != want {
					t.Fatalf("%s expected alert visible=%v", path, want)
				}
			}
		}
		for _, kind := range []string{"opens", "closeds", "directs"} {
			staleRoom(t, client, "/rooms/"+kind+"/"+id+"/edit")
		}
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=2"); err != nil {
		t.Fatal(err)
	}
	staleRoom(t, client, "/rooms/1")
	if !strings.Contains(client.Get("/", 200).Body.String(), alert) {
		t.Fatal("missing alert on the empty home page")
	}
}

func TestBrowserLastRoom(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, author, reader := twoReaders(t)
	runRoomBrowser(t, db, "last-room", author, reader)
}

func TestWelcome(t *testing.T) {
	t.Parallel()
	db, _, member := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	secure := webtest.New(t, app, "https://campfire.example")
	secure.SetSession(controllers.SessionCookie, member)
	remembered := webtest.Cookie(t, secure.Get("/rooms/1", 200), "last_room")
	if !remembered.Secure || !remembered.HttpOnly || remembered.SameSite != http.SameSiteLaxMode {
		t.Fatal(remembered)
	}
	client := signedIn(t, app, member)
	backLinks := func(want string) {
		t.Helper()
		for _, path := range []string{"/rooms/directs/new?list=1", "/account/edit", "/users/me/push_subscriptions"} {
			if !strings.Contains(controllertest.Unversioned(client.Get(path, 200).Body.String()), `<a href="`+want+`" class="btn btn--icon"><img src="/assets/arrow-left.svg" alt="Back"`) {
				t.Fatalf("%s should return to %q", path, want)
			}
		}
	}
	welcome := func(want string) {
		backLinks(want)
		t.Helper()
		if got := client.Get("/", 302).Header().Get("Location"); got != want {
			t.Fatalf("welcome redirected to %q, want %q", got, want)
		}
		if !controllertest.HasTag(client.Get("/searches", 200).Body.String(), "a", "href", want, "aria-label", "Exit search") {
			t.Fatalf("search should return to %q", want)
		}
	}
	welcome("/rooms/1")
	client.Get("/rooms/1", 200)
	if got := client.Get("/rooms", 302).Header().Get("Location"); got != "/rooms/2" {
		t.Fatalf("room index followed the visit cookie to %q", got)
	}
	for _, value := range []string{"bad", "999"} {
		client.SetCookie(requestCookie("last_room", value))
		welcome("/rooms/1")
	}
	earliest := time.Now().UTC().AddDate(20, 0, 0).Truncate(time.Second)
	visit := client.Get("/rooms/2", 200)
	latest := time.Now().UTC().AddDate(20, 0, 0)
	welcome("/rooms/2")
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=2 AND room_id=2"); err != nil {
		t.Fatal(err)
	}
	welcome("/rooms/1")
	if got := client.Get("/rooms", 302).Header().Get("Location"); got != "/rooms/1" {
		t.Fatalf("index exposed revoked room %q", got)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=2"); err != nil {
		t.Fatal(err)
	}
	client.Get("/", 200)
	client.Get("/rooms", 200)
	backLinks("/")
	if !controllertest.HasTag(client.Get("/searches", 200).Body.String(), "a", "href", "/", "aria-label", "Exit search") {
		t.Fatal("search should return to the empty welcome page")
	}
	cookie := webtest.Cookie(t, visit, "last_room")
	if cookie.Value != "2" || cookie.Path != "/" || !cookie.HttpOnly || cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Expires.Before(earliest) || cookie.Expires.After(latest) {
		t.Fatal(cookie)
	}
}

func roomActors(t *testing.T) (*sql.DB, *webtest.Session, *webtest.Session, *webtest.Session) {
	t.Helper()
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	session := func(token string, err error) *webtest.Session {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return signedIn(t, app, token)
	}
	admin := session(accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}))
	invite, err := accounts.Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	var links accounts.MailLinks
	join := func(name string) *webtest.Session {
		return session(links.Join(ctx, records, invite.Code, "", accounts.Registration{Name: name, Email: name + "@example.org", Password: "secret123456"}))
	}
	return db, admin, join("grace"), join("pat")
}

func TestRoomBroadcasts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, admin, creator, guest := roomActors(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	log := cable.Log{DB: records}
	heads := func() (positions [3]int64) {
		t.Helper()
		for i := range positions {
			n, err := log.Head(ctx, chat.DirectoryTopic(int64(i+1)))
			if err != nil {
				t.Fatal(err)
			}
			positions[i] = n
		}
		return
	}
	save := func(actor *webtest.Session, method, path, name, location string, want [3]int64, users ...string) {
		t.Helper()
		fields := url.Values{"room[name]": {name}, "user_ids[]": users, "authenticity_token": {actor.GetToken("/rooms/1")}}
		if method != "POST" {
			fields.Set("_method", method)
		}
		status := http.StatusFound
		if location == "" {
			status = http.StatusForbidden
		}
		before := heads()
		if got := actor.Post(path, fields, status).Header().Get("Location"); got != location {
			t.Fatalf("%s redirected to %q, want %q", path, got, location)
		}
		after := heads()
		for i, n := range want {
			if got := after[i] - before[i]; got != n {
				t.Errorf("%s %q user %d received %d refreshes, want %d", path, name, i+1, got, n)
			}
		}
	}
	all := [3]int64{1, 1, 1}
	save(creator, "POST", "/rooms/opens", "Garden", "/rooms/2", all)
	save(guest, "PUT", "/rooms/opens/2", "Forbidden", "", [3]int64{})
	save(creator, "PUT", "/rooms/opens/2", "Orchard", "/rooms/2", all)
	room, err := chat.Rooms.Find(ctx, records, 2)
	if err != nil || room.Name != "Orchard" {
		t.Fatal(room, err)
	}
	save(admin, "POST", "/rooms/closeds", "Private", "/rooms/3", [3]int64{1, 0, 1}, "1", "3")
	save(guest, "PUT", "/rooms/closeds/3", "Forbidden", "", [3]int64{}, "3")
	// A removed member needs one refresh to drop the old sidebar entry.
	save(creator, "PUT", "/rooms/closeds/2", "Restricted", "/rooms/2", all, "1", "2")
	save(creator, "PUT", "/rooms/closeds/2", "Renamed", "/rooms/2", [3]int64{1, 1, 0}, "1", "2")

	// Lifting a ban doesn't add memberships for rooms created during it.
	// Only a transition to open grants everyone access again.
	if err := accounts.SetBan(ctx, store, 1, 3, true); err != nil {
		t.Fatal(err)
	}
	original := [3]int64{1, 1, 0}
	save(admin, "POST", "/rooms/opens", "New", "/rooms/4", original)
	if err := accounts.SetBan(ctx, store, 1, 3, false); err != nil {
		t.Fatal(err)
	}
	save(admin, "PATCH", "/rooms/opens/4", "New name", "/rooms/4", original)
	if _, err := chat.RoomFor(ctx, records, 3, 4); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("renaming granted a new membership: %v", err)
	}
	save(admin, "PATCH", "/rooms/closeds/4", "Closed", "/rooms/4", original, "1", "2")
	save(admin, "PATCH", "/rooms/opens/4", "Open again", "/rooms/4", all)
	if _, err := chat.RoomFor(ctx, records, 3, 4); err != nil {
		t.Fatalf("reopening missed an active user: %v", err)
	}
}

func TestStalePingSelection(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, admin, _, _ := roomActors(t)
	store := events.Store{DB: sqlite.Wrap(db)}
	const path = "/rooms/directs"
	ping := func(ids ...string) url.Values {
		t.Helper()
		return url.Values{"authenticity_token": {admin.GetToken(path + "/new?list=1")}, "user_ids[]": ids}
	}
	settings := func(room, title string, names ...string) {
		t.Helper()
		body := admin.Get(path+strings.TrimPrefix(room, "/rooms")+"/edit", 200).Body.String()
		if strings.Count(body, `class="member `) != len(names) || !strings.Contains(body, "<title>Edit settings for "+title+"</title>") {
			t.Errorf("wrong participants or title for %s, want %s", room, title)
		}
		for _, name := range names {
			if !strings.Contains(body, "<strong>"+name+"</strong>") {
				t.Errorf("%s settings lost %s", room, name)
			}
		}
	}
	group := admin.Post(path, ping("2", "3"), 302).Header().Get("Location")
	pair := admin.Post(path, ping("3"), 302).Header().Get("Location")
	if group == pair {
		t.Fatal("group collapsed to pair")
	}
	original := admin.Post(path, ping("2"), 302).Header().Get("Location")
	self := admin.Post(path, ping(), 302).Header().Get("Location")
	settings(self, "Ada", "Ada")
	stale := ping("3", "2", "3")
	reject := func() {
		t.Helper()
		body := admin.Post(path, stale, 422).Body.String()
		if !strings.Contains(body, "Choose people who still have access") ||
			!controllertest.HasTag(body, "input", "name", "user_ids[]", "value", "3", "checked", "checked") || controllertest.HasTag(body, "input", "name", "user_ids[]", "value", "2") {
			t.Fatal("expected the active selection and an explanation")
		}
		admin.Get(group, 200)
		settings(original, "grace", "grace")
		settings(group, "grace and pat", "grace", "pat")
		if got := admin.Post(path, ping("3"), 302).Header().Get("Location"); got != pair {
			t.Fatal("inactive participant disappeared from the group identity", got)
		}
	}
	if err := accounts.SetBan(ctx, store, 1, 2, true); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := accounts.SetBan(ctx, store, 1, 2, false); err != nil {
		t.Fatal(err)
	}
	if got := admin.Post(path, stale, 302).Header().Get("Location"); got != group {
		t.Fatal("lost the group after unban", got)
	}
	if err := accounts.Deactivate(ctx, store, 1, 2); err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestRoomManagement(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, admin, creator, guest := roomActors(t)
	records := sqlite.Wrap(db)
	const open = "/rooms/opens"
	const closed = "/rooms/closeds"
	const direct = "/rooms/directs"
	post := func(s *webtest.Session, method, path string, want int, ids ...string) string {
		t.Helper()
		values := url.Values{"room[name]": {"Private"}, "user_ids[]": ids, "authenticity_token": {s.GetToken("/rooms/1")}}
		if method != "POST" {
			values.Set("_method", method)
		}
		return s.Post(path, values, want).Header().Get("Location")
	}
	menu := func(s *webtest.Session, path string, allowed bool) {
		t.Helper()
		body := s.Get(path, 200).Body.String()
		for _, kind := range []string{open, closed, direct} {
			if strings.Contains(body, kind+"/new") != (kind == direct || allowed && kind == open) {
				t.Fatalf("wrong creation links for %s on %s", kind, path)
			}
		}
	}
	menu(creator, "/rooms/1", true)
	creator.Get(closed+"/new", 200)
	if got := post(creator, "POST", closed, 302, "1", "2"); got != "/rooms/2" {
		t.Fatal(got)
	}
	staleRoom(t, guest, "/rooms/2")
	staleRoom(t, guest, open+"/2/edit")
	if strings.Contains(guest.Get("/users/me/sidebar", 200).Body.String(), "Private") {
		t.Fatal("private room leaked")
	}
	creator.Get(closed+"/2/edit", 200)
	post(creator, "PATCH", open+"/2", 302)
	if !controllertest.HasTag(guest.Get("/rooms/2", 200).Body.String(), "a", "href", "/rooms/opens/2/edit", "aria-label", "Settings for this room") {
		t.Fatal("missing guest settings link")
	}
	const path = "/users/me/sidebar"
	frame := func(tag string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Header.Set("Turbo-Frame", "user_sidebar")
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		return guest.Do(r, want)
	}
	page := frame("", 200)
	tag := page.Header().Get("ETag")
	if tag == "" || !strings.Contains(page.Body.String(), "Private") {
		t.Fatal("open room missing from sidebar or missing validator")
	}
	if hit := frame(tag, 304); hit.Body.Len() != 0 || hit.Header().Get("ETag") != tag {
		t.Fatal("sidebar revalidation changed the validator or sent a body")
	}
	if !strings.Contains(page.Body.String(), `data-settings="/rooms/opens/2/edit"`) || strings.Contains(page.Body.String(), `href="/rooms/opens/2/edit"`) {
		t.Fatal("sidebar should update current room settings without duplicate edit links")
	}
	for _, kind := range []string{open, closed} {
		body := guest.Get(kind+"/2/edit", 200).Body.String()
		if !strings.Contains(body, "Private") || !strings.Contains(body, "grace") {
			t.Fatal("missing room name or people")
		}
		for _, control := range []string{"room[name]", "user_ids[]", "Save room", "Delete room", "Give everyone access"} {
			if strings.Contains(body, control) {
				t.Fatalf("guest offered %s", control)
			}
		}
	}
	post(guest, "PUT", closed+"/2", 403, "3")
	post(admin, "PUT", closed+"/2", 302, "1", "2")
	if stale := frame(tag, 200); stale.Header().Get("ETag") == tag || strings.Contains(stale.Body.String(), "Private") {
		t.Fatal("sidebar retained the room after membership revocation")
	}
	staleRoom(t, guest, "/rooms/2")
	if got := post(creator, "POST", direct, 302, "1", "1"); got != "/rooms/3" {
		t.Fatal(got)
	}
	if got := post(admin, "POST", direct, 302, "2"); got != "/rooms/3" {
		t.Fatal(got)
	}
	for client, other := range map[*webtest.Session]string{admin: "grace", creator: "Ada"} {
		body := client.Get("/rooms/3", 200).Body.String()
		if !controllertest.HasTag(body, "a", "href", "/rooms/directs/3/edit", "aria-label", "Settings for this Ping") {
			t.Fatal("missing direct settings")
		}
		if !strings.Contains(body, `Ping with </span><span id="room-name">`+other+"</span>") {
			t.Fatal("wrong direct participant")
		}
	}
	webtest.AssertRedirect(t, admin.Get(open+"/2", 302), "/rooms/2")
	post(creator, "POST", direct, 422, "999")
	post(creator, "POST", closed, 400, "bad")
	post(creator, "POST", closed, 422)
	for _, actor := range []*webtest.Session{admin, creator} {
		for _, path := range []string{open + "/3", closed + "/3"} {
			staleRoom(t, actor, path)
			staleRoom(t, actor, path+"/edit")
			if got := post(actor, "PATCH", path, 302, "1", "2", "3"); got != "/" {
				t.Fatalf("direct room conversion redirected to %q", got)
			}
		}
	}
	staleRoom(t, guest, "/rooms/3")
	room, err := chat.Rooms.Find(ctx, records, 3)
	if err != nil || room.Type != chat.Direct {
		t.Fatal(room, err)
	}
	members, err := chat.Memberships.Where(chat.Memberships.RoomID.Eq(room.ID)).All(ctx, records)
	if err != nil || len(members) != 2 || members[0].Involvement != "everything" || members[1].Involvement != "everything" {
		t.Fatalf("direct membership after attempted conversion: %v, %v", members, err)
	}
	if member, err := chat.Member(ctx, records, 3, 3); err != nil || member {
		t.Fatal("direct conversion exposed the conversation", member, err)
	}
	admin.Post("/account", url.Values{"_method": {"PATCH"}, "authenticity_token": {admin.GetToken("/account/edit")}, "account[restrict_room_creation]": {"0", "1"}}, 302)
	menu(creator, "/rooms/1", false)
	menu(admin, "/rooms/1", true)
	if _, err := (chat.RoomChange{Type: chat.Open, Name: "Stale"}).Save(ctx, events.Store{DB: records}, 2, 0); !errors.Is(err, accounts.ErrForbidden) {
		t.Fatalf("stale permission at insert: %v", err)
	}
	creator.Get(open+"/new", 403)
	creator.Get(closed+"/new", 403)
	post(creator, "POST", open, 403)
	post(creator, "POST", closed, 403, "2")
	post(creator, "POST", direct, 302, "3")
	admin.Get(open+"/new", 200)
	// Direct participants may delete only their own conversation via
	// the directs route. The ordinary route retains creator/admin checks.
	post(guest, "DELETE", direct+"/3", 302)
	post(guest, "DELETE", "/rooms/4", 403)
	if got := post(guest, "DELETE", direct+"/4", 302); got != "/" {
		t.Fatal(got)
	}
	staleRoom(t, creator, "/rooms/4")
	poll, registerErr := chat.RoomCleanup(records)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if worked, err := poll(ctx); err != nil || !worked {
		t.Fatal(worked, err)
	}
	if _, err := chat.Rooms.Find(ctx, records, 4); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("direct room survived cleanup", err)
	}
	post(guest, "DELETE", direct+"/1", 302)
	post(admin, "DELETE", direct+"/2", 302)
	admin.Get("/rooms/2", 200)
	post(creator, "DELETE", direct+"/2", 302)
	post(admin, "DELETE", open+"/3", 302)
	post(creator, "DELETE", "/rooms/1", 403)
	admin.Get("/rooms/3", 200)
	creator.Get("/rooms/2", 200)
	if !strings.Contains(creator.Get(direct+"/3/edit", 200).Body.String(), `aria-label="Delete Ping"`) {
		t.Fatal("no direct delete form")
	}
	if got := post(admin, "DELETE", direct+"/3", 302); got != "/" {
		t.Fatal(got)
	}
	staleRoom(t, creator, "/rooms/3")

	if _, err := db.ExecContext(t.Context(), "CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END"); err != nil {
		t.Fatal(err)
	}
	post(admin, "PATCH", open+"/2", 500)
	staleRoom(t, guest, "/rooms/2")
	post(admin, "DELETE", "/rooms/2", 500)
	creator.Get("/rooms/2", 200)
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER fail"); err != nil {
		t.Fatal(err)
	}
	post(creator, "DELETE", "/rooms/2", 302)
	post(admin, "DELETE", "/rooms/1", 302)
	menu(creator, "/", false)
	if !strings.Contains(admin.Get("/", 200).Body.String(), "No rooms yet") {
		t.Fatal("missing empty state")
	}
}

func TestRoomSelfRemoval(t *testing.T) {
	t.Parallel()
	db, admin, member := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	owner := signedIn(t, app, admin)
	other := signedIn(t, app, member)
	const closed = "/rooms/closeds/2"
	const open = "/rooms/opens/2"
	token := owner.GetToken(closed + "/edit")
	fields := url.Values{"_method": {"PUT"}, "authenticity_token": {token}, "room[name]": {"Just us"}, "user_ids[]": {"1", "2"}}
	owner.Post(closed, fields, 302)
	for _, path := range []string{closed, open} {
		owner.Get("/rooms/1", 200)
		webtest.AssertRedirect(t, owner.Get(path, 302), "/rooms/2")
		if got := owner.Get("/", 302).Header().Get("Location"); got != "/rooms/2" {
			t.Errorf("%s did not remember the visit: %s", path, got)
		}
	}
	fields.Set("user_ids[]", "2")
	if got := owner.Post(closed, fields, 302).Header().Get("Location"); got != "/" {
		t.Errorf("removed member redirected to %s", got)
	}
	webtest.AssertRedirect(t, owner.Get("/", 302), "/rooms/1")
	const alert = "Room not found or inaccessible"
	if !strings.Contains(owner.Get("/rooms/1", 200).Body.String(), alert) {
		t.Error("missing self-removal alert")
	}
	if strings.Contains(owner.Get("/rooms/1", 200).Body.String(), alert) {
		t.Error("self-removal alert survived a refresh")
	}
	fields.Set("room[name]", "Stale")
	fields.Add("user_ids[]", "1")
	for _, path := range []string{closed, open} {
		staleRoom(t, owner, path+"/edit")
		if got := owner.Post(path, fields, 302).Header().Get("Location"); got != "/" {
			t.Fatalf("stale update redirected to %q", got)
		}
	}
	staleRoom(t, owner, "/rooms/2")
	room, err := chat.Rooms.Find(t.Context(), records, 2)
	if err != nil || room.Name != "Just us" || room.Type != chat.Closed {
		t.Fatal(room, err)
	}
	other.Get("/rooms/2", 200)
}
