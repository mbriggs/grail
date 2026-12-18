package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

func TestBrowserDirects(t *testing.T) { runBrowser(t, "directs") }

func TestRoomAdministration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	admin, join := installed(t, db)
	member := newBrowser(web.Routes(db))
	expect(t, member.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[name]", "Bea")
	data.Set("user[email_address]", "bea@example.org")
	expect(t, member.request(join, data, nil), 302, "/")
	for _, kind := range []string{"opens", "closeds", "directs"} {
		expect(t, member.request("/rooms/"+kind+"/new", nil, nil), 200, "")
	}
	prompt := admin.request("/rooms/directs/new", nil, nil).Body.String()
	if !strings.Contains(prompt, `role="combobox"`) || strings.Contains(prompt, "Bea") {
		t.Fatal("new conversation should search without loading all member names")
	}
	list := admin.request("/rooms/directs/new?list=1", nil, nil).Body.String()
	if !strings.Contains(list, `name="user_ids[]" value="2"`) || strings.Contains(list, `name="user_ids[]" value="1"`) {
		t.Fatal("checkbox fallback should offer other active users")
	}
	expect(t, member.request("/rooms/closeds", url.Values{"room[name]": {"Plans"}, "user_ids[]": {"2"}}, nil), 302, "/rooms/2")
	expect(t, admin.request("/rooms/2", nil, nil), 302, "/")
	edit := url.Values{"_method": {"PATCH"}, "room[name]": {"Plans"}, "user_ids[]": {"1", "2"}}
	expect(t, admin.request("/rooms/opens/2", edit, nil), 302, "/")
	expect(t, member.request("/rooms/opens/2", edit, nil), 302, "/rooms/2")
	expect(t, admin.request("/rooms/2", nil, nil), 200, "")
	expect(t, member.request("/rooms/opens/1", edit, nil), 403, "")
	expect(t, admin.request("/rooms/closeds/2/edit", nil, nil), 200, "")
	_, err := db.Exec(ctx, "UPDATE memberships SET involvement='nothing' WHERE room_id=2 AND user_id=2")
	check(t, err)
	edit.Set("user_ids[]", "2")
	expect(t, admin.request("/rooms/closeds/2", edit, nil), 302, "/rooms/2")
	expect(t, admin.request("/rooms/2", nil, nil), 302, "/")
	m, err := chat.Memberships.Where(chat.Memberships.RoomID.Eq(2)).First(ctx, db)
	check(t, err)
	if m.UserID != 2 || m.Involvement != "nothing" {
		t.Fatal("lost membership preferences")
	}
	policy := url.Values{"account[settings][restrict_room_creation_to_administrators]": {"0", "1"}}
	for _, method := range []string{"PATCH", "PUT"} {
		policy.Set("_method", method)
		expect(t, member.request("/account", policy, nil), 403, "")
		expect(t, admin.request("/account", policy, nil), 302, "/account/edit")
	}
	for _, kind := range []string{"opens", "closeds"} {
		expect(t, member.request("/rooms/"+kind+"/new", nil, nil), 403, "")
		expect(t, member.request("/rooms/"+kind, url.Values{"room[name]": {"No"}}, nil), 403, "")
	}
	expect(t, admin.request("/rooms/opens", url.Values{"room[name]": {"News"}}, nil), 302, "/rooms/3")
	expect(t, member.request("/rooms/3", nil, nil), 200, "")
	remove := url.Values{"_method": {"DELETE"}}
	expect(t, member.request("/rooms/directs/3", remove, nil), 302, "/")
	expect(t, member.request("/rooms/3", remove, nil), 403, "")
	expect(t, member.request("/rooms/directs", url.Values{"user_ids[]": {"1"}}, nil), 302, "/rooms/4")
	expect(t, admin.request("/rooms/directs", url.Values{"user_ids[]": {"2", "2"}}, nil), 302, "/rooms/4")
	for _, kind := range []string{"opens", "closeds"} {
		expect(t, admin.request("/rooms/"+kind+"/4", edit, nil), 302, "/")
		expect(t, member.request("/rooms/"+kind+"/4", edit, nil), 302, "/")
	}
	if _, err := chat.Rooms.Update(ctx, db, 4, chat.Rooms.Kind.Set("open")); err == nil {
		t.Fatal("promoted a direct room")
	}
	res := admin.request("/rooms/4", nil, nil)
	expect(t, res, 200, "")
	if !strings.Contains(res.Body.String(), "Bea") || strings.Contains(res.Body.String(), "Plans") {
		t.Fatal("incorrect room list")
	}
	for _, view := range []struct {
		viewer      *browser
		other, self string
	}{{admin, "Bea", "Ada"}, {member, "Ada", "Bea"}} {
		settings := view.viewer.request("/rooms/directs/4/edit", nil, nil)
		expect(t, settings, 200, "")
		body := settings.Body.String()
		if !strings.Contains(body, "<div>"+view.other+"</div>") || strings.Contains(body, "<div>"+view.self+"</div>") || strings.Contains(body, "user_ids[]") {
			t.Errorf("direct settings should show only %s without a membership form", view.other)
		}
		profile := view.viewer.request(profilePath, nil, nil)
		expect(t, profile, 200, "")
		shared, direct, ok := strings.Cut(profile.Body.String(), `<h2>Direct conversations</h2>`)
		news := `<a href="/rooms/3">News</a>`
		conversation := `<a href="/rooms/4">` + view.other + `</a>`
		if !ok || !strings.Contains(shared, news) || strings.Contains(direct, news) || !strings.Contains(direct, conversation) || strings.Contains(shared, conversation) {
			t.Errorf("incorrect profile room groups for %s", view.other)
		}
	}
	expect(t, admin.request("/rooms/directs/4", remove, nil), 302, "/")
	expect(t, member.request("/rooms/4", nil, nil), 302, "/")
	expect(t, admin.request("/rooms/3", remove, nil), 302, "/")
	expect(t, member.request("/rooms/3", nil, nil), 302, "/")
	room, err := chat.Rooms.Find(ctx, db, 3)
	check(t, err)
	if room.Kind != "closed" {
		t.Fatal("pending room still open")
	}
	newcomer := newBrowser(web.Routes(db))
	expect(t, newcomer.request(join, nil, nil), 200, "")
	data.Set("user[email_address]", "cal@example.org")
	expect(t, newcomer.request(join, data, nil), 302, "/")
	expect(t, newcomer.request("/rooms/3", nil, nil), 302, "/")
	expect(t, newcomer.request("/rooms/1", nil, nil), 200, "")
	for range 2 {
		worked, err := chat.DestroyOneRoom(ctx, db)
		check(t, err)
		if !worked {
			t.Fatal("missing cleanup job")
		}
	}
	if _, err := chat.Rooms.Find(ctx, db, 3); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("room not removed")
	}
}

func TestRoomTrace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	admin, join := installed(t, db)
	member := newBrowser(web.Routes(db))
	expect(t, member.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[email_address]", "bea@example.org")
	expect(t, member.request(join, data, nil), 302, "/")
	expect(t, member.request("/rooms/1", nil, nil), 200, "")
	var steps [][2]any
	path := regexp.MustCompile(`^/rooms/[0-9]+$`)
	step := func(b *browser, endpoint string, fields url.Values) string {
		w := b.request(endpoint, fields, nil)
		location := w.Header().Get("Location")
		steps = append(steps, [2]any{w.Code, path.ReplaceAllString(location, "/rooms/:id")})
		return location
	}
	form := url.Values{"room[name]": {"Team"}, "user_ids[]": {"1"}}
	shared := step(admin, "/rooms/closeds", form)
	form.Set("_method", "PATCH")
	step(admin, "/rooms/opens/2", form)
	form.Set("user_ids[]", "2")
	step(admin, "/rooms/closeds/2", form)
	step(admin, shared, nil)
	direct := step(admin, "/rooms/directs", url.Values{"user_ids[]": {"2"}})
	if step(member, "/rooms/directs", url.Values{"user_ids[]": {"1", "1"}}) != direct {
		t.Fatal("duplicate direct")
	}
	step(member, "/rooms/opens/3", form)
	step(member, "/rooms/directs/2", url.Values{"_method": {"DELETE"}})
	room, err := chat.Rooms.Find(ctx, db, 3)
	check(t, err)
	memberships, err := chat.Rooms.Memberships.For(room).All(ctx, db)
	check(t, err)
	var involvement []string
	for _, m := range memberships {
		involvement = append(involvement, m.Involvement)
	}
	got, err := json.Marshal(map[string]any{"steps": steps, "involvement": involvement, "private": room.Kind == "direct"})
	check(t, err)
	raw, err := os.ReadFile("testdata/rooms.json")
	check(t, err)
	var fixture map[string]any
	check(t, json.Unmarshal(raw, &fixture))
	want, err := json.Marshal(fixture)
	check(t, err)
	if string(got) != string(want) {
		t.Fatalf("Go %s\nRails %s", got, want)
	}
}

func TestDirectConcurrency(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	installed(t, db)
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES ('Bea','bea@example.org','unused'),('Cal','cal@example.org','unused')`)
	check(t, err)
	type result struct {
		room chat.Room
		err  error
	}
	start := make(chan struct{})
	results := make(chan result, 12)
	for n := range 12 {
		go func() {
			<-start
			sender := chat.User{ID: int64(1 + n%2)}
			room, err := sender.Direct(ctx, db, 3-sender.ID)
			results <- result{room, err}
		}()
	}
	close(start)
	var id int64
	for range 12 {
		r := <-results
		check(t, r.err)
		if id != 0 && r.room.ID != id {
			t.Fatal("duplicate direct room")
		}
		id = r.room.ID
	}
	a := chat.User{ID: 1}
	group, err := a.Direct(ctx, db, 3, 2, 2)
	check(t, err)
	if group.ID == id {
		t.Fatal("group matched pair")
	}
	pair, err := a.Direct(ctx, db, 2)
	check(t, err)
	if pair.ID != id {
		t.Fatal("pair lost after group creation")
	}
	if _, err := a.Direct(ctx, db, 999); !errors.Is(err, chat.ErrRoom) {
		t.Fatal("accepted nonexistent user")
	}
	count, err := chat.Rooms.Where(chat.Rooms.Kind.Eq("direct")).Count(ctx, db)
	check(t, err)
	if count != 2 {
		t.Fatalf("got %d direct rooms", count)
	}
}

// Keep the caller's transaction open after Direct releases its savepoint.
// A separate writer must be able to update the membership, but not the room.
func TestDirectRoomLock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	installed(t, db)
	user := chat.User{ID: 1}
	room, err := user.Direct(ctx, db)
	check(t, err)
	owner, err := db.Begin(ctx)
	check(t, err)
	defer owner.Rollback(ctx)
	found, err := user.Direct(ctx, owner)
	check(t, err)
	if found.ID != room.ID {
		t.Fatal(found.ID, room.ID)
	}
	other, err := db.Begin(ctx)
	check(t, err)
	defer other.Rollback(ctx)
	_, err = other.Exec(ctx, "SET LOCAL lock_timeout='1s'")
	check(t, err)
	tag, err := other.Exec(ctx, "UPDATE memberships SET updated_at=now() WHERE room_id=$1 AND user_id=$2", room.ID, user.ID)
	check(t, err)
	if tag.RowsAffected() != 1 {
		t.Fatal(tag)
	}
	_, err = chat.Rooms.Where(chat.Rooms.ID.Eq(room.ID)).ForUpdate().SkipLocked().Take(ctx, other)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("room was not locked", err)
	}
	check(t, owner.Rollback(ctx))
	_, err = chat.Rooms.Where(chat.Rooms.ID.Eq(room.ID)).ForUpdate().NoWait().Take(ctx, other)
	check(t, err)
}

func TestRoomRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	admin, _ := installed(t, db)
	edit := url.Values{"_method": {"PATCH"}, "room[name]": {"Changed"}, "user_ids[]": {"1", "999"}}
	expect(t, admin.request("/rooms/closeds/1", edit, nil), 422, "")
	_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT fail_cleanup CHECK (queue <> 'campfire.destroy_room')")
	check(t, err)
	if err := chat.RemoveRoom(ctx, db, chat.User{ID: 1}, 1, false); err == nil {
		t.Fatal("cleanup enqueue should have failed")
	}
	room, err := chat.Rooms.Find(ctx, db, 1)
	check(t, err)
	if room.Kind != "open" || room.Name != "All Talk" {
		t.Fatal("failed room write leaked")
	}
	expect(t, admin.request("/rooms/1", nil, nil), 200, "")
}

func TestRoomCleanupDuringRejoin(t *testing.T) {
	t.Parallel()
	for _, commit := range []bool{false, true} {
		t.Run(map[bool]string{true: "commit", false: "rollback"}[commit], func(t *testing.T) {
			db := database(t)
			installed(t, db)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			_, err := db.Exec(ctx, "INSERT INTO messages(room_id,creator_id,body) VALUES (1,1,'keep me')")
			check(t, err)
			check(t, chat.RemoveRoom(ctx, db, chat.User{ID: 1}, 1, false))

			join, err := db.Begin(ctx)
			check(t, err)
			defer join.Rollback(ctx)
			_, err = join.Exec(ctx, "INSERT INTO memberships(room_id,user_id) VALUES (1,1)")
			check(t, err)

			done := make(chan error, 1)
			go func() {
				worked, err := chat.DestroyOneRoom(ctx, db)
				if err == nil && !worked {
					err = errors.New("no room cleanup claimed")
				}
				done <- err
			}()
			// The membership's foreign key holds a key-share lock on the room.
			// Resolve the writer only once cleanup has reached that lock.
			for {
				var waiting bool
				check(t, join.QueryRow(ctx, `SELECT EXISTS (
					SELECT FROM pg_locks WHERE NOT granted
					AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
				)`).Scan(&waiting))
				if waiting {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("cleanup finished before rejoin resolved: %v", err)
				case <-time.After(10 * time.Millisecond):
				}
			}
			if commit {
				check(t, join.Commit(ctx))
			} else {
				check(t, join.Rollback(ctx))
			}
			check(t, <-done)
			var room, member, message bool
			check(t, db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM rooms WHERE id=1),
				EXISTS (SELECT FROM memberships WHERE room_id=1),
				EXISTS (SELECT FROM messages WHERE room_id=1)`).Scan(&room, &member, &message))
			if room != commit || member != commit || message != commit {
				t.Fatalf("room=%t membership=%t message=%t, want all %t", room, member, message, commit)
			}
		})
	}
}

func TestRoomCleanupDependentFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	admin, _ := installed(t, db)
	// Restrict one grandchild so the failure occurs inside the cascade.
	_, err := db.Exec(ctx, `
		INSERT INTO messages(room_id,creator_id,body) VALUES (1,1,'first'), (1,1,'second');
		INSERT INTO boosts(message_id,booster_id,content) SELECT id,1,'yes' FROM messages WHERE room_id=1;
		CREATE TABLE retained_boosts(boost_id bigint CONSTRAINT keep_boost REFERENCES boosts);
		INSERT INTO retained_boosts SELECT max(id) FROM boosts`)
	check(t, err)
	response := admin.request("/rooms/1", url.Values{"_method": {"DELETE"}}, nil)
	expect(t, response, 302, "/")
	id := response.Header().Get("X-Request-ID")
	var attempts []string
	ctx = job.WithObserver(ctx, func(worker context.Context, event job.Event) {
		if event.Kind == job.Started {
			attempts = append(attempts, job.CurrentEnvironment(worker).RequestID)
		}
	})
	worked, err := chat.DestroyOneRoom(ctx, db)
	if !worked || !record.Constraint(err, record.ForeignKeyViolation, "keep_boost") {
		t.Fatalf("cleanup worked=%v error=%v, want restricted boost", worked, err)
	}
	assertState := func(rooms, messages, boosts, jobs int) {
		t.Helper()
		var got [5]int
		check(t, db.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM rooms WHERE id=1),
			(SELECT count(*) FROM messages WHERE room_id=1),
			(SELECT count(*) FROM boosts),
			(SELECT count(*) FROM grail_jobs.pending WHERE queue='campfire.destroy_room'),
			(SELECT count(*) FROM memberships WHERE room_id=1)`).Scan(&got[0], &got[1], &got[2], &got[3], &got[4]))
		if want := [5]int{rooms, messages, boosts, jobs, 0}; got != want {
			t.Fatalf("rooms, messages, boosts, cleanup jobs, memberships = %v, want %v", got, want)
		}
	}
	assertState(1, 2, 2, 1)
	room, err := chat.Rooms.Find(ctx, db, 1)
	check(t, err)
	if room.Kind != "closed" || room.MessagesCount != 2 {
		t.Fatalf("after failure kind=%s count=%d", room.Kind, room.MessagesCount)
	}
	// Release the restriction and advance only the recorded retry.
	tag, err := db.Exec(ctx, `DELETE FROM retained_boosts;
		UPDATE grail_jobs.pending SET available_at=clock_timestamp()
		WHERE queue='campfire.destroy_room' AND attempts=1 AND failed_at IS NULL
		AND claim_token IS NULL AND last_error LIKE '%keep_boost%'`)
	check(t, err)
	if tag.RowsAffected() != 1 {
		t.Fatal("missing cleanup retry")
	}
	worked, err = chat.DestroyOneRoom(ctx, db)
	check(t, err)
	if !worked {
		t.Fatal("cleanup retry not claimed")
	}
	assertState(0, 0, 0, 0)
	if id == "" || len(attempts) != 2 || attempts[0] != id || attempts[1] != id {
		t.Fatalf("cleanup request %q reached attempts %q", id, attempts)
	}
}

func TestSidebarOrdering(t *testing.T) {
	t.Parallel()
	db := database(t)
	admin, _ := installed(t, db)
	ctx := t.Context()
	_, err := db.Exec(ctx, `
		INSERT INTO users(name,email_address,password_digest) VALUES
			('Bea','bea@example.org','unused'),('Cal','cal@example.org','unused');
		INSERT INTO rooms(name,kind,creator_id,updated_at) VALUES
			('','direct',1,'2001-01-01'),('','direct',1,'2002-01-01'),
			('alpha','closed',1,'2003-01-01'),('Archive','open',1,'2004-01-01'),
			('','direct',2,'2005-01-01');
		INSERT INTO memberships(room_id,user_id) VALUES
			(2,1),(2,2),(3,1),(3,3),(4,1),(5,1),(6,2),(6,3);
		UPDATE memberships SET unread_at='2001-01-01' WHERE room_id=2 AND user_id=1`)
	check(t, err)
	links := regexp.MustCompile(`(?s)href="/rooms/([0-9]+)"(.*?)</a>`)
	peers := map[string]string{"2": "Bea", "3": "Cal"}
	assertSidebar := func(want string) {
		t.Helper()
		response := admin.request("/rooms/1", nil, nil)
		expect(t, response, 200, "")
		_, nav, _ := strings.Cut(response.Body.String(), `<nav aria-label="Rooms">`)
		nav, _, _ = strings.Cut(nav, "</nav>")
		var ids []string
		for _, link := range links.FindAllStringSubmatch(nav, -1) {
			ids = append(ids, link[1])
			// The membership filter selects the viewer's rooms. The
			// participant preload selects the other people in those rooms.
			if name := peers[link[1]]; name != "" && !strings.HasSuffix(link[2], name) {
				t.Fatalf("want %s in %s", name, link[0])
			}
		}
		if strings.Join(ids, ",") != want || strings.Count(nav, `class="unread"`) != 1 {
			t.Fatalf("want room order %s with one unread conversation, got %s", want, nav)
		}
	}
	assertSidebar("1,4,5,3,2")
	// An already unread conversation moves to the top on its next message.
	_, err = (chat.User{ID: 2}).Post(ctx, db, 2, chat.Post{Body: "again"})
	check(t, err)
	assertSidebar("1,4,5,2,3")
}

func TestRoomIndex(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	expect(t, b.request("/rooms/opens", url.Values{"room[name]": {"News"}}, nil), 302, "/rooms/2")
	expect(t, b.request("/rooms/1", nil, nil), 200, "")
	// Home remembers the last visit. The index selects the last accessible room.
	expect(t, b.request("/", nil, nil), 302, "/rooms/1")
	expect(t, b.request("/rooms", nil, nil), 302, "/rooms/2")
	for _, step := range []struct {
		id     int
		target string
	}{{2, "/rooms/1"}, {1, "/"}} {
		_, err := db.Exec(t.Context(), "DELETE FROM memberships WHERE room_id=$1 AND user_id=1", step.id)
		check(t, err)
		expect(t, b.request("/rooms", nil, nil), 302, step.target)
	}
	expect(t, b.request("/", nil, nil), 200, "")
}
