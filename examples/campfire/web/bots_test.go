package web_test

import (
	"errors"
	"html"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBotAdministration(t *testing.T) {
	t.Parallel()
	db, admin, member := twoReaders(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/account/bots"
	const origin = "http://campfire.example"
	client := webtest.New(t, app, origin)
	client.Get(path, 302)
	client.SetSession(controllers.SessionCookie, admin)
	csrf := client.GetToken(path + "/new")
	fields := url.Values{"authenticity_token": {csrf}, "user[name]": {"Bender"}, "user[role]": {"administrator"}}
	client.Post(path, url.Values{"user[name]": {"Bender"}}, 403)
	bad := webtest.File{Field: "user[avatar]", Name: "bad.png", Data: []byte("invalid")}
	webtest.AssertRedirect(t, client.Do(webtest.Multipart(t, path, fields, bad), 302), path+"/new")
	if !strings.Contains(client.Get(path+"/new", 200).Body.String(), "Avatar is too large") {
		t.Fatal("missing alert")
	}
	webtest.AssertRedirect(t, client.Post(path, fields, 302), path)
	key, err := accounts.BotCredentials.Find(ctx, records, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(t.Context(), `INSERT INTO rooms(name,type,creator_id) VALUES('Private','Rooms::Direct',1);
 INSERT INTO memberships(room_id,user_id) VALUES(last_insert_rowid(),3)`); execErr != nil {
		t.Fatal(execErr)
	}
	page := client.Get(path, 200)
	text := html.UnescapeString(page.Body.String())
	if page.Header().Get("Cache-Control") != "no-store" || strings.Contains(text, "Private") || strings.Count(text, "curl -") != 8 {
		t.Fatal("unexpected bot directory")
	}
	for _, cmd := range []string{"curl -d 'Hello!' " + origin + "/rooms/1/" + key.Key() + "/messages", "curl -H 'Authorization: Bearer " + key.Key() + "' -d 'Hello!' " + origin + "/rooms/1/bot/messages"} {
		if !strings.Contains(text, cmd) {
			t.Fatal("missing room command")
		}
	}
	client.Get(path+"/2/edit", 404)
	client.Get(path+"/0/edit", 404)
	client.Get(path+"/invalid/edit", 404)
	fields.Set("_method", "PATCH")
	client.Post(path+"/0?id=3", fields, 404)
	client.Post(path+"/invalid/key?id=3", fields, 404)
	client.Do(webtest.Multipart(t, path+"/3", fields, bad), 302)
	if !strings.Contains(client.Get(path+"/3/edit", 200).Body.String(), "Avatar is too large") {
		t.Fatal("missing edit alert")
	}
	client.SetSession(controllers.SessionCookie, member)
	checkProfile := func(active bool) {
		t.Helper()
		body := client.Get("/users/3", 200).Body.String()
		if strings.Contains(body, "Message Bender") != active || strings.Contains(body, "Bender is no longer on this account") == active {
			t.Fatal("wrong bot availability")
		}
		for _, private := range []string{"mailto:", "/ban", "/session/transfers/", key.Key()} {
			if strings.Contains(body, private) {
				t.Fatal("unexpected account details on bot profile")
			}
		}
		if strings.Contains(client.Get("/account/users", 200).Body.String(), "Bender") {
			t.Fatal("bot appeared in the people directory")
		}
	}
	checkProfile(true)
	csrf = client.GetToken("/users/me/profile")
	fields.Set("authenticity_token", csrf)
	for _, target := range []string{path, path + "/new", path + "/3/edit", path + "/invalid/edit"} {
		client.Get(target, 403)
	}
	client.Post(path+"/3/key", fields, 403)
	client.Post(path+"/3", fields, 403)
	fields.Set("_method", "DELETE")
	client.Post(path+"/3", fields, 403)
	fields.Del("_method")
	client.Post(path, fields, 403)
	if _, authenticateBotErr := accounts.AuthenticateBot(ctx, records, key.Key()); authenticateBotErr != nil {
		t.Fatal(authenticateBotErr)
	}

	manager := signedIn(t, app, admin)
	csrf = manager.GetToken(path + "/3/edit")
	reset := webtest.Form(t, "PUT", path+"/3/key", url.Values{"authenticity_token": {csrf}})
	webtest.AssertRedirect(t, manager.Do(reset, 302), path)
	rotated, err := accounts.BotCredentials.Find(ctx, records, 3)
	if err != nil || rotated.Key() == key.Key() {
		t.Fatal("bot key did not change", err)
	}
	if _, err := accounts.AuthenticateBot(ctx, records, rotated.Key()); err != nil {
		t.Fatal(err)
	}

	remove := url.Values{"authenticity_token": {csrf}, "_method": {"DELETE"}}
	manager.Post(path+"/2", remove, 404)
	webtest.AssertRedirect(t, manager.Post(path+"/3", remove, 302), path)
	if bot, err := accounts.Users.Find(ctx, records, 3); err != nil || bot.Status != "deactivated" {
		t.Fatal("bot still active", err)
	}
	if _, err := accounts.AuthenticateBot(ctx, records, rotated.Key()); !errors.Is(err, accounts.ErrUnauthorized) {
		t.Fatal("deleted bot credential", err)
	}
	manager.Post(path+"/3", remove, 404)
	manager.Get(path+"/3/edit", 404)
	checkProfile(false)
}

func TestBotPartialEdit(t *testing.T) {
	t.Parallel()
	db, admin, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, admin)
	const path = "/account/bots"
	const bot = path + "/3"
	csrf := client.GetToken(path + "/new")
	upload := func(target, fixture string, fields url.Values, status int) string {
		t.Helper()
		data, readFileErr := fs.ReadFile(os.DirFS("."), fixture)
		if readFileErr != nil {
			t.Fatal(readFileErr)
		}
		fields.Set("authenticity_token", csrf)
		if target == bot {
			fields.Set("_method", "PUT")
		}
		file := webtest.File{Field: "user[avatar]", Name: "avatar.png", Data: data}
		return client.Do(webtest.Multipart(t, target, fields, file), status).Header().Get("Location")
	}
	const oversized = "testdata/oversized.png"
	fields := url.Values{"user[name]": {"Bender"}, "user[webhook_url]": {""}}
	if got := upload(path, oversized, fields, 302); got != path+"/new" {
		t.Fatal(got)
	}
	client.Post(path, fields, 302)
	before, err := accounts.BotForEdit(t.Context(), records, 1, 3)
	if err != nil || before.Name != "Bender" || before.WebhookURL != "" {
		t.Fatal(before, err)
	}
	if got := upload(bot, oversized, url.Values{}, 302); got != bot+"/edit" {
		t.Fatal(got)
	}
	if !strings.Contains(client.Get(bot+"/edit", 200).Body.String(), "Avatar is too large") {
		t.Fatal("missing avatar alert")
	}
	const icon = "assets/app-icon-192.png"
	upload(bot, icon, url.Values{"user[name]": {"one", "two"}}, 400)
	after, err := accounts.BotForEdit(t.Context(), records, 1, 3)
	if err != nil || after != before {
		t.Fatal("invalid edit persisted", err)
	}
	if got := upload(bot, icon, url.Values{}, 302); got != path {
		t.Fatal(got)
	}
	after, err = accounts.BotForEdit(t.Context(), records, 1, 3)
	if err != nil || after.AvatarPath == before.AvatarPath || after.Name != before.Name {
		t.Fatal("avatar-only update", err)
	}
	fields.Set("_method", "PUT")
	fields.Set("user[webhook_url]", "https://example.org/hook")
	client.Post(bot, fields, 302)
	after, err = accounts.BotForEdit(t.Context(), records, 1, 3)
	if err != nil || after.WebhookURL != "https://example.org/hook" {
		t.Fatal(after, err)
	}
	if got := upload(bot, "assets/campfire-icon.png", url.Values{"user[name]": {""}}, 302); got != bot+"/edit" {
		t.Fatalf("blank name should reject the whole edit, got %q", got)
	}
	if saved, botForEditErr := accounts.BotForEdit(t.Context(), records, 1, 3); botForEditErr != nil || saved != after {
		t.Fatal("rejected rename changed the bot, webhook or avatar", botForEditErr)
	}
	fields.Del("user[webhook_url]")
	fields.Set("user[name]", "Bender's Friend")
	client.Post(bot, fields, 302)
	after, err = accounts.BotForEdit(t.Context(), records, 1, 3)
	if err != nil || after.Name != "Bender's Friend" || after.WebhookURL != "" {
		t.Fatal(after, err)
	}
}

func TestBrowserBots(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, _ := twoReaders(t)
	poll, registerErr := chat.Webhooks(sqlite.Wrap(db), 1<<20, web.LoadMessageStreams().Append)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat":
			w.Header().Set("Content-Type", "text/plain")
			testcases.WriteString(t, w, "Ready for deployment")
		case "/poll":
			if ok, err := poll(r.Context()); err != nil || !ok {
				http.Error(w, "no pending webhook", 500)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	runRoomBrowser(t, db, "bots", admin, server.URL)
}
