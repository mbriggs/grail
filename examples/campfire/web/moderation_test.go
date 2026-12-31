package web_test

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"slices"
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
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestModeration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	member := signInForTest(t, db)
	exec := func(s string) {
		t.Helper()
		if _, execErr := db.ExecContext(t.Context(), s); execErr != nil {
			t.Fatal(execErr)
		}
	}
	count := func(table string, want int) {
		t.Helper()
		var n int
		if scanErr := db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); scanErr != nil || n != want {
			t.Fatalf("%s got %d want %d: %v", table, n, want, scanErr)
		}
	}
	exec("INSERT INTO memberships(room_id,user_id) VALUES (1,2)")
	exec(`INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(2,'https://web.push.apple.com/x','key','auth','test',1,1)`)
	exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<51)
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) SELECT 1,2,'spam',n,n FROM seq`)
	exec("INSERT INTO boosts(message_id,booster_id,content,created_at) SELECT id,1,'Hi',1 FROM messages")
	// Banning a booster leaves reactions on other people's messages intact.
	exec("INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'keep','keep',1)")
	exec("INSERT INTO boosts(message_id,booster_id,content,created_at) SELECT id,2,'Hi',1 FROM messages WHERE body='keep'")
	const origin = "http://campfire.example"
	login := func(address string, status int) {
		t.Helper()
		guest := webtest.New(t, app, origin)
		fields := url.Values{"email_address": {"customer@example.org"}, "password": {"test password"}, "authenticity_token": {guest.GetToken("/session/new")}}
		req := webtest.Form(t, "POST", "/session", fields)
		req.Header.Set("X-Forwarded-For", "203.0.113.99")
		req.RemoteAddr = address
		guest.Do(req, status)
	}
	for _, ip := range []string{"203.0.113.1:20", "[::ffff:203.0.113.1]:30", "[2001:db8::1]:30", "127.0.0.1:20", "10.0.0.1:20", "[::1]:20", "[::ffff:192.168.1.1]:20", "169.254.1.1:20", "[fe80::1]:20", "[fd12::1]:20"} {
		login(ip, 302)
	}
	actor := signedIn(t, app, admin)
	victim := webtest.New(t, app, origin)
	victim.SetSession(controllers.SessionCookie, member)
	csrf := victim.GetToken("/rooms/1")
	victim.Post("/users/1/ban", url.Values{"authenticity_token": {csrf}}, 403)
	victim.Post("/users/1/ban", url.Values{"_method": {"DELETE"}, "authenticity_token": {csrf}}, 403)
	if setBanErr := accounts.SetBan(ctx, store, 1, 1, true); !errors.Is(setBanErr, accounts.ErrForbidden) {
		t.Fatal("self-ban", setBanErr)
	}
	exec("CREATE TRIGGER offline BEFORE INSERT ON grail_jobs_pending BEGIN SELECT RAISE(ABORT,'offline'); END")
	if setBanErr := accounts.SetBan(ctx, store, 1, 2, true); setBanErr == nil {
		t.Fatal("accepted failed enqueue")
	}
	count("bans", 0)
	count("grail_cable_messages", 0)
	victim.Get("/rooms/1", 200)
	exec("DROP TRIGGER offline")
	moderate := func(method string) {
		t.Helper()
		form := actor.Get("/users/2", 200)
		fields := url.Values{"authenticity_token": {webtest.Token(t, form)}}
		if method == "DELETE" {
			fields.Set("_method", method)
		}
		webtest.AssertRedirect(t, actor.Post("/users/2/ban", fields, 302), "/users/2")
	}
	moderate("POST")
	count("users WHERE id=2 AND status='banned'", 1)
	count("grail_jobs_pending WHERE queue='users.remove_banned_content'", 1)
	count("sessions", 1)
	count("push_subscriptions", 1)
	count("bans", 2)
	count("bans WHERE user_id=2 AND ip_address IN ('203.0.113.1','2001:db8::/64')", 2)
	victim.Get("/rooms/1", 302)
	login("203.0.113.1:20", 429)
	login("[2001:db8::1]:30", 429)
	login("[2001:db8::beef:1]:30", 429)
	login("[2001:db8:0:1::1]:30", 401)
	login("203.0.113.99:20", 401)
	login("10.0.0.1:20", 401)
	moderate("DELETE")
	count("users WHERE id=2 AND status='active'", 1)
	count("push_subscriptions", 1)
	count("bans", 0)
	victim.Get("/rooms/1", 302)
	login("203.0.113.1:20", 302)
	exec("INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,2,'after','after',0)")
	exec("INSERT INTO boosts(message_id,booster_id,content,created_at) SELECT id,1,'Hi',1 FROM messages WHERE body='after'")
	exec("INSERT INTO message_files(message_id,filename,byte_size) SELECT id,'file',1 FROM messages")
	exec("INSERT INTO message_file_parts SELECT id,0,x'01' FROM messages")
	if reindexMessagesErr := chat.ReindexMessages(ctx, records); reindexMessagesErr != nil {
		t.Fatal(reindexMessagesErr)
	}
	poll, registerErr := chat.BannedContent(records, web.LoadMessageStreams().Remove)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	exec("CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END")
	if ok, pollErr := poll(ctx); !ok || pollErr == nil {
		t.Fatal("missing worker failure", ok, pollErr)
	}
	count("messages", 53)
	count("boosts", 53)
	count("message_files", 53)
	count("message_file_parts", 53)
	count("message_search_index", 53)
	exec("DROP TRIGGER fail")
	jobtest.MakeDue(t, records, accounts.Removals)
	for _, want := range []int{3, 2} {
		jobtest.Work(t, poll)
		count("messages", want)
		count("boosts", want)
		count("message_files", want)
		count("message_file_parts", want)
		count("message_search_index", want)
	}
	count("boosts WHERE booster_id=2", 1)
	count("grail_jobs_pending", 0)
	count("messages WHERE body IN ('keep','after')", 2)
	events, err := (cable.Log{DB: records}).Read(ctx, chat.Topic(1), 0, 100)
	if err != nil || len(events) != 51 {
		t.Fatal("removal events", len(events), err)
	}
}

func TestPeopleVisibility(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	admin := signedIn(t, handler, token)
	member := webtest.New(t, handler, origin)
	member.SetSession(controllers.SessionCookie, signInForTest(t, db))
	_, err = db.ExecContext(t.Context(), `WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<500)
 INSERT INTO users(name,email_address,password_digest,status)
 SELECT 'Zed',n||'@example.org','private',CASE n WHEN 499 THEN 'banned' ELSE 'active' END FROM seq;
 INSERT INTO users(name,email_address,password_digest,status,bio)
 VALUES('Departed','private@example.org','private','deactivated','Former bio')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		client *webtest.Session
		page   string
		count  int
		next   bool
	}{
		{admin, "", 501, true}, {admin, "?page=2", 1, false}, {member, "", 501, false}, {member, "?page=2", 0, false},
	} {
		body := test.client.Get("/account/users"+test.page, 200).Body.String()
		if strings.Contains(body, ">Members</h2>") != (test.page == "") {
			t.Fatalf("expected a single members heading on the first page, got page %q", test.page)
		}
		if strings.Contains(body, `src="/account/users?page=`) != test.next || strings.Contains(body, "Next page") != test.next {
			t.Fatalf("unexpected pagination on %s", test.page)
		}
		if strings.Count(body, `alt="" loading="lazy"`) != test.count {
			t.Fatalf("expected one lazy portrait per row on %s", test.page)
		}
		if strings.Contains(body, "Administrators") != (test.page == "") || strings.Count(body, "<li ") != test.count || strings.Contains(body, "@example.org") || strings.Contains(body, "private") {
			t.Fatalf("unexpected directory on %s: %d", test.page, strings.Count(body, "<li "))
		}
	}
	for _, frame := range []string{"people_2", "people_1", ""} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/account/users?page=2", nil)
		if frame != "" {
			r.Header.Set("Turbo-Frame", frame)
		}
		w := admin.Do(r, 200)
		body := w.Body.String()
		if strings.Contains(body, "<!doctype html>") == (frame == "people_2") ||
			!strings.Contains(body, `id="people_2"`) || strings.Count(body, ">Zed</strong>") != 1 ||
			!slices.Contains(w.Header().Values("Vary"), "Turbo-Frame") {
			t.Fatalf("directory frame %q: %d bytes, vary %q", frame, len(body), w.Header().Values("Vary"))
		}
	}
	for _, path := range []string{"/account/users", "/account/edit"} {
		member.Get(path+"?page=0", 404)
		member.Get(path+"?page=1&page=2", 404)
	}
	for client, members := range map[*webtest.Session]int{admin: 1, member: 0} {
		body := client.Get("/account/edit?page=2", 200).Body.String()
		if !strings.Contains(body, `id="people_2"`) || !strings.Contains(body, ">Administrators</h2>") || strings.Count(body, ">Zed</strong>") != members {
			t.Errorf("expected administrators and %d remaining members on settings page two", members)
		}
	}
	member.Get("/users/501", 404)
	for _, client := range []*webtest.Session{member, admin} {
		checkDepartedProfile(t, client, "/users/503", "Departed")
		client.Get("/users/504", 404)
	}
	if html := member.Get("/users/1", 200).Body.String(); strings.Contains(html, "@example.org") || strings.Contains(html, "/ban") {
		t.Fatal("leaked administrator controls or address")
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET email_address='ada?subject=test@example.org' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if body := admin.Get("/users/1", 200).Body.String(); !strings.Contains(body, `href="mailto:ada%3Fsubject=test@example.org"`) {
		t.Fatal("address became mail headers")
	}
	if html := admin.Get("/users/501", 200).Body.String(); !strings.Contains(html, "Remove ban") || !strings.Contains(html, "499@example.org") {
		t.Fatal("missing moderation controls")
	}
}

func checkDepartedProfile(t *testing.T, client *webtest.Session, path, name string) {
	t.Helper()
	body := client.Get(path, 200).Body.String()
	if !strings.Contains(body, name+" is no longer on this account") || !strings.Contains(body, `alt="Profile avatar"`) {
		t.Fatal("missing departed author")
	}
	for _, private := range []string{"Former bio", "@example.org", "mailto:", "<form", "/session/transfers/", "/ban"} {
		if strings.Contains(body, private) {
			t.Errorf("departed profile contained %q", private)
		}
	}
}

func TestAccountMembers(t *testing.T) {
	t.Setenv("RESET_KEY", "")
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	admin := signedIn(t, app, token)
	member := webtest.New(t, app, origin)
	member.SetSession(controllers.SessionCookie, signInForTest(t, db))
	if _, execErr := db.ExecContext(t.Context(), `UPDATE users SET name='Bea' WHERE id=2;
 INSERT INTO searches(user_id,query) VALUES(2,'recent');
 INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(2,'https://push.example.org','key','auth','agent',1,1);
 INSERT INTO rooms(name,type,creator_id) VALUES('Private',?,1);
 INSERT INTO memberships(room_id,user_id) VALUES (1,2),(2,1),(2,2);
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(2,2,'Keep me','m',1)`, chat.Direct); execErr != nil {
		t.Fatal(execErr)
	}

	const self, other = "/account/users/1", "/account/users/2"
	fields := func(token, method, role string) url.Values {
		return url.Values{"authenticity_token": {token}, "_method": {method}, "user[role]": {role}}
	}
	csrf := member.GetToken("/rooms/1")
	if strings.Contains(member.Get("/account/edit", 200).Body.String(), "account[voice_notes_enabled]") {
		t.Fatal("member offered admin controls")
	}
	member.Post("/account", url.Values{"authenticity_token": {csrf}, "_method": {"PATCH"}, "account[voice_notes_enabled]": {"0"}}, 403)
	// Authorization precedes target lookup and form validation.
	member.Post("/users/missing/ban", url.Values{"authenticity_token": {csrf}}, 403)
	member.Post("/users/missing/ban", fields(csrf, "DELETE", ""), 403)
	member.Post("/account/users/missing", fields(csrf, "DELETE", ""), 403)
	member.Post(self, url.Values{"authenticity_token": {csrf}, "_method": {"PATCH"}}, 403)
	member.Post("/account", url.Values{"authenticity_token": {csrf}, "_method": {"PATCH"}}, 403)
	member.Post(other, fields(csrf, "PATCH", "administrator"), 403)
	member.Post(self, fields(csrf, "DELETE", ""), 403)
	edit := admin.Get("/account/edit", 200)
	if !strings.Contains(edit.Body.String(), "Make Bea an administrator") || strings.Contains(edit.Body.String(), "Remove Ada") {
		t.Fatal(edit.Body.String())
	}
	csrf = webtest.Token(t, edit)
	// Even an administrator cannot write through the profile route.
	for _, method := range []string{"PATCH", "PUT", "DELETE"} {
		admin.Post("/users/2", fields(csrf, method, "administrator"), 405)
	}
	admin.Get(other, 405)
	if strings.Contains(edit.Body.String(), "account[verify_email_addresses]") {
		t.Fatal("offered verification without email")
	}
	set := func(key string, values ...string) {
		t.Helper()
		admin.Post("/account", url.Values{"_method": {"PUT"}, "authenticity_token": {csrf}, "account[" + key + "]": values}, 302)
	}
	check := func(restricted, voice bool) {
		t.Helper()
		a, accountSettingsErr := (accounts.Viewer{UserID: 1, Administrator: true}).AccountSettings(ctx, records)
		if accountSettingsErr != nil || a.RestrictRoomCreation != restricted || a.VoiceNotesEnabled != voice {
			t.Fatalf("room restriction %t, voice notes %t: %v", a.RestrictRoomCreation, a.VoiceNotesEnabled, accountSettingsErr)
		}
		room := member.Get("/rooms/1", 200).Body.String()
		if strings.Contains(room, `id="record"`) != voice || strings.Contains(room, `id="recording"`) != voice {
			t.Fatal("member composer disagrees with voice setting")
		}
	}
	check(false, true)
	set("restrict_room_creation", "0", "1")
	set("voice_notes_enabled", "0")
	check(true, false)
	set("voice_notes_enabled", "0", "1")
	check(true, true)
	admin.Post(self, fields(csrf, "PATCH", "member"), 403)
	admin.Post(self, fields(csrf, "DELETE", ""), 403)
	admin.Get("/rooms/1", 200)
	admin.Post(other, fields(csrf, "PATCH", "bot"), 403)
	admin.Post(other, fields(csrf, "PATCH", "administrator"), 302)
	if !strings.Contains(admin.Get("/account/edit", 200).Body.String(), "Make Bea a member") {
		t.Fatal("promotion missing")
	}
	admin.Post(other, fields(csrf, "PATCH", "member"), 302)
	admin.Post(other, fields(csrf, "DELETE", ""), 302)
	member.Get("/rooms/1", 302)
	checkDepartedProfile(t, admin, "/users/2", "Bea")
	admin.Post("/users/2/ban", fields(csrf, "DELETE", ""), 404)
	admin.Post(other, fields(csrf, "PATCH", "administrator"), 404)
	var rooms, messages, sessions int
	err = db.QueryRowContext(t.Context(), `SELECT (SELECT group_concat(room_id) FROM memberships WHERE user_id=2),
 (SELECT count(*) FROM messages WHERE creator_id=2),(SELECT count(*) FROM sessions WHERE user_id=2)`).Scan(&rooms, &messages, &sessions)
	if err != nil || rooms != 2 || messages != 1 || sessions != 0 {
		t.Fatalf("rooms %d messages %d sessions %d: %v", rooms, messages, sessions, err)
	}
	user, err := accounts.Users.Find(ctx, records, 2)
	if err != nil || user.Status != "deactivated" || !strings.HasPrefix(user.Email(), "customer-deactivated-") || !strings.HasSuffix(user.Email(), "@example.org") {
		t.Fatal("deactivation did not release the original address", err)
	}
	if n, err := accounts.Searches.Count(ctx, records); err != nil || n != 0 {
		t.Fatal("search history retained", n, err)
	}
	if n, err := accounts.PushSubscriptions.Count(ctx, records); err != nil || n != 0 {
		t.Fatal("push subscription retained", n, err)
	}
	signInForTest(t, db) // The original email is available again.
}

func TestAccountSelfRemoval(t *testing.T) {
	t.Parallel()
	db, token, other := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	admin := signedIn(t, app, token)
	otherAdmin := signedIn(t, app, other)
	const edit = "/account/edit"
	const self = "/account/users/1"
	fields := func(method string) url.Values {
		return url.Values{"authenticity_token": {admin.GetToken(edit)}, "_method": {method}, "user[role]": {"administrator"}}
	}
	if admin.Post(self, fields("PUT"), 302).Header().Get("Location") != edit {
		t.Fatal("wrong redirect after role update")
	}
	admin.Post(self, fields("DELETE"), 403)
	admin.Post("/account/users/2", fields("PATCH"), 302)
	if admin.Post(self, fields("DELETE"), 302).Header().Get("Location") != edit {
		t.Fatal("wrong redirect after self-removal")
	}
	admin.Get(edit, 302)
	html := otherAdmin.Get(edit, 200).Body.String()
	if strings.Contains(html, `href="/users/1"`) || !strings.Contains(html, "Account name") {
		t.Fatal("expected only the surviving administrator")
	}
	if !strings.Contains(html, ">Administrators</h2>") || strings.Contains(html, ">Members</h2>") {
		t.Fatal("expected only the administrators heading after the last member was promoted")
	}
}

// An administrator can share a network with someone they ban.
func TestAdministratorNetwork(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(ctx, `UPDATE users SET role='member' WHERE id=2;
 UPDATE sessions SET ip_address='2001:db8::7' WHERE user_id=2;
 INSERT INTO sessions(user_id,token_digest,expires_at,ip_address) VALUES(2,'phone',9999999999,'203.0.113.7')`); err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	admin := signedIn(t, app, token)
	send := func(address, method string, status int) {
		t.Helper()
		fields := url.Values{"authenticity_token": {admin.GetToken("/users/2")}}
		if method == "DELETE" {
			fields.Set("_method", method)
		}
		req := webtest.Form(t, "POST", "/users/2/ban", fields)
		req.RemoteAddr = address
		admin.Do(req, status)
	}
	send("[2001:db8::1]:20", "POST", 302)
	bans, err := accounts.Bans.All(ctx, records)
	if err != nil || len(bans) != 1 || bans[0].IPAddress != "203.0.113.7" {
		t.Fatal("banned the administrator's network, or not the other one", bans, err)
	}
	// Later the administrator turns up on the banned network, and can only lift the ban.
	send("203.0.113.7:20", "POST", 429)
	member := webtest.New(t, app, "http://campfire.example")
	req := webtest.Form(t, "POST", "/users/2/ban", url.Values{"authenticity_token": {member.GetToken("/session/new")}, "_method": {"DELETE"}})
	req.RemoteAddr = "203.0.113.7:20"
	webtest.AssertRedirect(t, member.Do(req, 303), "/session/new")
	send("203.0.113.7:20", "DELETE", 302)
	if n, err := accounts.Bans.Count(ctx, records); err != nil || n != 0 {
		t.Fatal("the ban is still there", n, err)
	}
}

func TestBannedAddress(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	if _, err := db.ExecContext(t.Context(), "INSERT INTO bans(user_id,ip_address) VALUES(2,'203.0.113.1')"); err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	actor := signedIn(t, app, token)
	const path = "/rooms/1/messages"
	const banned = "203.0.113.1:20"
	fields := url.Values{"authenticity_token": {actor.GetToken("/rooms/1")}, "message[body]": {"Hello"}}
	post := func(address string, status int) {
		t.Helper()
		req := webtest.Form(t, "POST", path, fields)
		req.Header.Set("Accept", "text/vnd.turbo-stream.html")
		req.RemoteAddr = address
		actor.Do(req, status)
	}
	post(banned, 429)
	actor.Get(path, 204)
	post("203.0.113.99:20", 200)
	read := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
	read.RemoteAddr = banned
	actor.Do(read, 200)
}

func TestBrowserAdminHandoff(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, ada, grace := roomMembers(t, "Grace")
	runRoomBrowser(t, db, "admin-handoff", ada, grace)
}
