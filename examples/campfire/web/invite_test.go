package web_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestInvitation(t *testing.T) {
	t.Setenv("RESET_KEY", "")
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(t.Context(), "INSERT INTO rooms(name,type,creator_id) VALUES('Private','Rooms::Closed',1),('General','Rooms::Open',1),('Direct','Rooms::Direct',1)"); execErr != nil {
		t.Fatal(execErr)
	}
	const origin = "http://campfire.example"
	admin := signedIn(t, app, token)
	code := regexp.MustCompile(`^[a-zA-Z0-9]{4}(-[a-zA-Z0-9]{4}){2}$`)
	link := func() string {
		t.Helper()
		invite, findErr := accounts.Invitations.Find(ctx, db, 1)
		if findErr != nil {
			t.Fatal(findErr)
		}
		if !code.MatchString(invite.Code) {
			t.Fatal("unexpected join code format")
		}
		return "/join/" + invite.Code
	}
	path := link()
	setup := admin.Get("/account/edit", 200)
	if !strings.Contains(setup.Body.String(), path) {
		t.Fatal("missing invitation")
	}
	webtest.AssertRedirect(t, admin.Get(path, 302), "/")
	guest := webtest.New(t, app, origin)
	guest.Get("/join/invalid", 404)
	fields := url.Values{"user[name]": {"Grace"}, "user[password]": {"secret123456"}, "user[email_address]": {"grace@example.org"}, "user[role]": {"administrator"}}
	fields.Set("authenticity_token", guest.GetToken(path))
	rejectOversizedAvatar(t, guest, path, fields)
	fields.Add("user[name]", "second")
	webtest.AssertRedirect(t, guest.Post(path, fields, 302), path)
	fields.Set("user[name]", "Grace")
	guest.Get(path, 200)
	webtest.AssertRedirect(t, admin.Post("/account/join_code", url.Values{"authenticity_token": {webtest.Token(t, setup)}}, 302), "/account/edit")
	guest.Post(path, fields, 404)
	guest.Get(path, 404)
	// A verification requirement must not lock everyone out when mail is disabled.
	if _, execErr := db.ExecContext(t.Context(), "UPDATE accounts SET verify_email_addresses=1"); execErr != nil {
		t.Fatal(execErr)
	}
	path = link()
	fields.Set("authenticity_token", guest.GetToken(path))
	webtest.AssertRedirect(t, guest.Post(path, fields, 302), "/")
	webtest.AssertRedirect(t, guest.Get(path, 302), "/")
	if user, findErr := accounts.Users.Find(ctx, db, 2); findErr != nil || user.Role != "member" {
		t.Fatal(user.Role, findErr)
	}
	memberships, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(2)).Order(chat.Memberships.RoomID.Asc()).All(ctx, db)
	if err != nil || len(memberships) != 2 {
		t.Fatal("new member grants", err)
	}
	for i, id := range []int64{1, 3} {
		if m := memberships[i]; m.RoomID != id || m.Involvement != "mentions" {
			t.Fatal(m.RoomID, m.Involvement)
		}
	}
	room := guest.Get("/rooms/1", 200)
	staleRoom(t, guest, "/rooms/2")
	guest.Get("/rooms/3", 200)
	staleRoom(t, guest, "/rooms/4")
	guest.Post("/account/join_code", url.Values{"authenticity_token": {webtest.Token(t, room)}}, 403)
	if link() != path {
		t.Fatal("member rotated the invite")
	}
	duplicate := webtest.New(t, app, origin)
	fields.Set("authenticity_token", duplicate.GetToken(path))
	webtest.AssertRedirect(t, duplicate.Post(path, fields, 302), "/session/new?email_address=grace%40example.org")
	duplicate.Get("/rooms/1", 302)
}

func TestBrowserInvitationRenewal(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, _ := twoReaders(t)
	runRoomBrowser(t, db, "invitation-renewal", admin)
}
