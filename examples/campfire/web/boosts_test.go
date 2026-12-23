package web_test

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBoostFrames(t *testing.T) {
	t.Parallel()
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
	if _, execErr := db.ExecContext(ctx, `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'Time to','a',1)`); execErr != nil {
		t.Fatal(execErr)
	}
	const origin = "http://campfire.example"
	const path = "/messages/1/boosts"
	guest := webtest.New(t, app, origin)
	guest.Get(path, 302)
	guest.SetSession(controllers.SessionCookie, signInForTest(t, db))
	guest.Get(path, 404)
	guest.Get(path+"/new", 404)
	client := signedIn(t, app, token)
	room := client.Get("/rooms/1", 200)
	csrf := webtest.Token(t, room)
	if !strings.Contains(room.Body.String(), `<lexxy-prompt trigger="@"`) || strings.Contains(room.Body.String(), `<lexxy-prompt trigger=":"`) {
		t.Fatal("offered an empty emoji picker")
	}
	if !strings.Contains(room.Body.String(), `id="quick-boosts"`) || strings.Count(room.Body.String(), `name="boost[content]"`) != 8 {
		t.Fatal("missing quick boosts")
	}
	for _, link := range []string{`data-boosts="` + path + `"`, `href="` + path + `/new"`} {
		if !strings.Contains(room.Body.String(), link) {
			t.Errorf("missing boost menu target %s", link)
		}
	}
	if !strings.Contains(client.Get(path+"/new", 200).Body.String(), `data-turbo-frame="boosting_message_1"`) {
		t.Fatal("wrong submission target")
	}
	client.Get("/messages/fake/boosts", 404)
	client.Post(path, url.Values{"boost[content]": {"yes"}}, 403)
	fields := url.Values{"authenticity_token": {csrf}, "boost[content]": {"one", "two"}}
	client.Post(path, fields, 400)
	fields.Set("boost[content]", " ")
	client.Post(path, fields, 422)
	fields.Set("boost[content]", "<em>yes</em>")
	fields.Set("boost[booster_id]", "2")
	webtest.AssertRedirect(t, client.Post(path, fields, 303), path)
	body := client.Get(path, 200).Body.String()
	if !strings.Contains(body, `data-booster="1"`) || !strings.Contains(body, `&lt;em&gt;yes&lt;/em&gt;`) || strings.Contains(body, "authenticity_token") {
		t.Fatal(body)
	}
	if !strings.Contains(body, `action="`+path+`/1"`) {
		t.Fatal("wrong boost delete path")
	}
	remove := url.Values{"authenticity_token": {csrf}, "_method": {"DELETE"}}
	client.Post(path+"/bad", remove, 404)
	client.Post(path+"/1", remove, 303)
	client.Post(path+"/1", remove, 404)
	if strings.Contains(client.Get(path, 200).Body.String(), `id="boost_1"`) {
		t.Fatal("deleted boost still present")
	}

	icon, err := os.ReadFile("assets/app-icon-192.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.AddEmoji(ctx, records, 1, "campfire", icon); err != nil {
		t.Fatal(err)
	}
	if _, err := (chat.Draft{Body: "Time to :campfire:", ClientMessageID: "party"}).Publish(ctx, events.Store{DB: records}, 1, 1, web.LoadMessageStreams().Append); err != nil {
		t.Fatal(err)
	}
	fields.Set("boost[content]", ":campfire:")
	client.Post(path, fields, 303)
	page := client.Get("/rooms/1", 200).Body.String()
	if strings.Count(page, `<lexxy-prompt trigger=":"`) != 1 || strings.Count(page, `class="custom-emoji"`) != 2 {
		t.Fatal("missing prompt, message emoji or boost emoji")
	}
	if strings.Count(page, `class="message__actions-menu"`) != 1 || strings.Count(page, `class="message__options-btn"`) != 2 {
		t.Fatal("expected two buttons sharing a single menu template")
	}
}

func TestBoostQueries(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	pool, takeCount := testdb.SQLiteQueries(t, db)
	app, err := web.Routes(sqlite.Wrap(pool))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	const path = "/messages/1/boosts"
	exec("INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'Hi','a',1)")
	exec("INSERT INTO boosts(message_id,booster_id,content,created_at) VALUES(1,1,'one',1),(1,1,'two',2)")
	takeCount()
	client.Get(path, 200)
	before := takeCount()
	exec("INSERT INTO boosts(message_id,booster_id,content,created_at) VALUES(1,2,'three',3)")
	index := client.Get(path, 200).Body.String()
	if got := takeCount(); got != before || !strings.Contains(index, `id="boost_3"`) || !strings.Contains(index, `data-booster="2"`) {
		t.Errorf("another booster changed calls from %d to %d or was missing from %s", before, got, index)
	}
	form := client.Get(path+"/new", 200).Body.String()
	if got := takeCount(); got != 2 {
		t.Errorf("boost form used %d calls, want session and authorized message only", got)
	}
	if !strings.Contains(form, `alt="Ada"`) {
		t.Errorf("missing current booster in %s", form)
	}
	csrf := client.GetToken("/rooms/1")
	fields := url.Values{"authenticity_token": {csrf}, "boost[content]": {"Thanks"}}
	write := func(path string, code int) {
		t.Helper()
		r := webtest.Form(t, "POST", path, fields)
		r.Header.Set("Prefer", "return=minimal")
		w := client.Do(r, code)
		if w.Header().Get("Location") != "" || code == 204 && w.Body.Len() != 0 {
			t.Fatalf("unexpected redirect or body for %s", path)
		}
	}
	takeCount()
	client.Post(path, fields, 303)
	client.Get(path, 200)
	fallback := takeCount()
	t.Logf("redirect and index used %d calls (%d for index)", fallback, before)
	write(path, 204)
	if got := takeCount(); got != fallback-before {
		t.Errorf("live boost used %d calls, want %d", got, fallback-before)
	}
	fields.Set("_method", "DELETE")
	write(path+"/5", 204)
	exec("DELETE FROM memberships WHERE room_id=1 AND user_id=1")
	write(path+"/4", 404)
	client.Get(path+"/new", 404)
	client.Get(path, 404)
}
