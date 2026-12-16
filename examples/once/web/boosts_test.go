package web_test

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBoostFrames(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	token, err := domain.SetUp(ctx, db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'Time to','a',1)`); err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	const path = "/messages/1/boosts"
	guest := webtest.New(t, app, origin)
	guest.Get(path, 302)
	guest.SetCookie(signInForTest(t, db))
	guest.Get(path, 404)
	guest.Get(path+"/new", 404)
	client := webtest.New(t, app, origin)
	client.SetCookie(&http.Cookie{Name: "session_token", Value: token})
	room := client.Get("/rooms/1", 200)
	csrf := webtest.Token(t, room)
	if !strings.Contains(room.Body.String(), `id="quick-boosts"`) || strings.Count(room.Body.String(), `name="boost[content]"`) != 8 {
		t.Fatal("missing quick boosts")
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
	if got := client.Post(path, fields, 303).Header().Get("Location"); got != path {
		t.Fatal(got)
	}
	body := client.Get(path, 200).Body.String()
	if !strings.Contains(body, `data-booster="1"`) || !strings.Contains(body, `&lt;em&gt;yes&lt;/em&gt;`) || strings.Contains(body, "authenticity_token") {
		t.Fatal(body)
	}
	remove := url.Values{"authenticity_token": {csrf}, "_method": {"DELETE"}}
	client.Post(path+"/bad", remove, 404)
	client.Post(path+"/1", remove, 303)
	client.Post(path+"/1", remove, 404)
	if strings.Contains(client.Get(path, 200).Body.String(), `id="boost_1"`) {
		t.Fatal("deleted boost still present")
	}
}
