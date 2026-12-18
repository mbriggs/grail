package web_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBotHistory(t *testing.T) {
	db, _, _ := twoReaders(t)
	ctx := t.Context()
	if err := accounts.CreateBot(ctx, db, 1, accounts.BotEdit{Name: "Bender"}); err != nil {
		t.Fatal(err)
	}
	bot, err := accounts.BotCredentials.Find(ctx, db, 3)
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := webtest.New(t, app, origin)
	const api = "/rooms/1/bot/messages"
	path := "/rooms/1/" + bot.Key() + "/messages"
	get := func(path string, header bool, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		if header {
			req.Header.Set("Authorization", "Bearer "+bot.Key())
		}
		return client.Do(req, code)
	}
	get(api, false, 302)
	for _, key := range []string{"bot_key", "bot%5Fkey"} {
		if w := get("/rooms/1/messages?"+key+"="+bot.Key(), false, 403); w.Header().Get("Location") != "" {
			t.Fatal("redirected a bot credential")
		}
	}
	empty := get(path, false, 200)
	if empty.Body.String() != "[]\n" || empty.Header().Get("X-Total-Count") != "0" || empty.Header().Get("Link") != "" {
		t.Fatal(empty.Body.String(), empty.Header())
	}
	_, err = db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<82)
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) SELECT 1,3,'<strong>Hi</strong>','private-'||x,1234567 FROM n;
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(2,1,'other room','other',100);`)
	if err != nil {
		t.Fatal(err)
	}
	check := func(path string, header bool, first, last int, next string) {
		t.Helper()
		w := get(path, header, 200)
		link := ""
		if next != "" {
			link = "<" + origin + next + `>; rel="next"`
		}
		if w.Header().Get("Link") != link || w.Header().Get("X-Total-Count") != "82" || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unexpected pagination or content headers")
		}
		var posts []struct {
			ID      int64
			Created string `json:"created_at"`
			Body    struct {
				Plain string `json:"plain_text"`
				HTML  string
			}
			Creator struct {
				ID         int64
				Name, Role string
				Avatar     string `json:"avatar_url"`
			}
			Room struct{ ID int64 }
			URL  string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &posts); err != nil || len(posts) != last-first+1 {
			t.Fatal(len(posts), err)
		}
		if strings.Contains(w.Body.String(), "private-") || strings.Contains(w.Body.String(), bot.Token) {
			t.Fatal("private fields in response")
		}
		for i, p := range posts {
			if p.ID != int64(first+i) || p.Created != "1970-01-01T00:00:01.234Z" || p.Body.Plain != "Hi" || p.Body.HTML != "<strong>Hi</strong>" || p.Creator.ID != 3 || p.Creator.Name != "Bender" || p.Creator.Role != "bot" || !strings.Contains(p.Creator.Avatar, "/avatar?v=i") || p.Room.ID != 1 || p.URL != fmt.Sprintf("%s/rooms/1/messages/%d", origin, p.ID) {
				t.Fatalf("unexpected post %+v", p)
			}
		}
	}
	check(api, true, 43, 82, api+"?before=43")
	check(path, true, 43, 82, api+"?before=43")
	check(path, false, 43, 82, path+"?before=43")
	check(path+"?before=43", false, 3, 42, path+"?before=3")
	check(path+"?before=3", false, 1, 2, "")
	check(api+"?after=1", true, 2, 41, api+"?after=41")
	check(api+"?after=41", true, 42, 81, api+"?after=81")
	check(api+"?after=81", true, 82, 82, "")
	check(api+"?after=82", true, 83, 82, "")
	check(api+"?before=41", true, 1, 40, "")
	get(api+"?before=83", true, 404)
	get(api+"?after=1&before=3", true, 400)
	get(api+"?after=1&after=2", true, 400)
	get(api+"?after=%ZZ", true, 400)
	get(api+"?before=43&after=%ZZ", true, 400)
	if w := get("/rooms/1/messages?bot_key=private;ignored", false, 400); w.Header().Get("Location") != "" {
		t.Fatal("malformed bot credential reached the login redirect")
	}
	// Edits by other writers need not touch the message timestamp.
	if _, err := db.Exec(`UPDATE messages SET body='Edited by another writer' WHERE id=82;
 UPDATE users SET name='New bot name' WHERE id=3`); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{origin, "https://another.example:8443", origin} {
		session := webtest.New(t, app, host)
		req := httptest.NewRequest("GET", api, nil)
		req.Header.Set("Authorization", "Bearer "+bot.Key())
		w := session.Do(req, 200)
		var rows []struct {
			URL     string
			Body    struct{ HTML string }
			Creator struct {
				Name   string
				Avatar string `json:"avatar_url"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 40 {
			t.Fatal(len(rows), err)
		}
		last := rows[len(rows)-1]
		if last.Body.HTML != "Edited by another writer" || last.Creator.Name != "New bot name" || last.URL != host+"/rooms/1/messages/82" || !strings.HasPrefix(last.Creator.Avatar, host+"/") {
			t.Fatal(last)
		}
		if len(w.Result().Cookies()) != 0 || w.Header().Get("Link") != "<"+host+api+"?before=43>; rel=\"next\"" {
			t.Fatal("bot request leaked browser state or reused another origin")
		}
	}
	if err := accounts.ResetBotKey(ctx, db, 1, 3); err != nil {
		t.Fatal(err)
	}
	get(api, true, 302)
	get(path, false, 302)
	bot, err = accounts.BotCredentials.Find(ctx, db, 3)
	if err != nil {
		t.Fatal(err)
	}
	get(api, true, 200)
	if _, err := db.Exec("DELETE FROM memberships WHERE room_id=1 AND user_id=3"); err != nil {
		t.Fatal(err)
	}
	get(api, true, 404)
}
