package web_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBotHistory(t *testing.T) {
	t.Parallel()
	db, _, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	if err := accounts.CreateBot(ctx, records, 1, accounts.BotEdit{Name: new("Bender")}); err != nil {
		t.Fatal(err)
	}
	bot, err := accounts.BotCredentials.Find(ctx, records, 3)
	if err != nil {
		t.Fatal(err)
	}
	pool, calls := testdb.SQLiteQueries(t, db)
	app, err := web.Routes(sqlite.Wrap(pool))
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := webtest.New(t, app, origin)
	const api = "/rooms/1/bot/messages"
	path := "/rooms/1/" + bot.Key() + "/messages"
	get := func(path string, header bool, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		if header {
			req.Header.Set("Authorization", "Bearer "+bot.Key())
		}
		return client.Do(req, code)
	}
	get(api, false, 302)
	get(api+"?after=bad", false, 302)
	for _, key := range []string{"bot_key", "bot%5Fkey"} {
		if w := get("/rooms/1/messages?"+key+"="+bot.Key(), false, 403); w.Header().Get("Location") != "" {
			t.Fatal("redirected a bot credential")
		}
	}
	calls()
	empty := get(path, false, 200)
	if n := calls(); n != 5+snapshotPragmas {
		t.Errorf("empty history used %d calls, want snapshot, credential, membership with count, page and commit", n)
	}
	if empty.Body.String() != "[]\n" || empty.Header().Get("X-Total-Count") != "0" || empty.Header().Get("Link") != "" {
		t.Fatal(empty.Body.String(), empty.Header())
	}
	_, err = db.ExecContext(t.Context(), `WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<82)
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
			Body struct {
				Plain string `json:"plain_text"`
				HTML  string
			}
			Created string `json:"created_at"`
			URL     string
			Creator struct {
				Name, Role string
				Avatar     string `json:"avatar_url"`
				ID         int64
			}
			ID   int64
			Room struct{ ID int64 }
		}
		if decodeErr := json.Unmarshal(w.Body.Bytes(), &posts); decodeErr != nil || len(posts) != last-first+1 {
			t.Fatal(len(posts), decodeErr)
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
	if _, execErr := db.ExecContext(t.Context(), `UPDATE messages SET body='Edited by another writer' WHERE id=82;
 UPDATE users SET name='New bot name' WHERE id=3`); execErr != nil {
		t.Fatal(execErr)
	}
	for _, host := range []string{origin, "https://another.example:8443", origin} {
		session := webtest.New(t, app, host)
		req := httptest.NewRequestWithContext(t.Context(), "GET", api, nil)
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
		if decodeErr := json.Unmarshal(w.Body.Bytes(), &rows); decodeErr != nil || len(rows) != 40 {
			t.Fatal(len(rows), decodeErr)
		}
		last := rows[len(rows)-1]
		if last.Body.HTML != "Edited by another writer" || last.Creator.Name != "New bot name" || last.URL != host+"/rooms/1/messages/82" || !strings.HasPrefix(last.Creator.Avatar, host+"/") {
			t.Fatal(last)
		}
		if len(w.Result().Cookies()) != 0 || w.Header().Get("Link") != "<"+host+api+"?before=43>; rel=\"next\"" {
			t.Fatal("bot request leaked browser state or reused another origin")
		}
	}
	// Follow the advertised cursor after a newer post and a backdated
	// import arrive. IDs alone cannot order these messages.
	if _, execErr := db.ExecContext(t.Context(), `INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 VALUES(84,1,3,'import','import',100),(85,1,3,'live','live',2000000)`); execErr != nil {
		t.Fatal(execErr)
	}
	checkPage := func(query string, want ...int) {
		t.Helper()
		w := get(api+query, true, 200)
		var rows []struct{ ID int }
		if decodeErr := json.Unmarshal(w.Body.Bytes(), &rows); decodeErr != nil || len(rows) != len(want) || w.Header().Get("X-Total-Count") != "84" {
			t.Fatal(rows, w.Header().Get("X-Total-Count"), decodeErr)
		}
		for i, id := range want {
			if rows[i].ID != id {
				t.Fatalf("%s row %d got %d, want %d", query, i, rows[i].ID, id)
			}
		}
	}
	checkPage("?before=3", 84, 1, 2)
	checkPage("?after=81", 82, 85)
	if _, execErr := db.ExecContext(t.Context(), "DELETE FROM messages WHERE id=43"); execErr != nil {
		t.Fatal(execErr)
	}
	get(api+"?before=43", true, 404)
	get(api+"?after=43", true, 404)
	if resetBotKeyErr := accounts.ResetBotKey(ctx, records, 1, 3); resetBotKeyErr != nil {
		t.Fatal(resetBotKeyErr)
	}
	get(api, true, 302)
	get(path, false, 302)
	bot, err = accounts.BotCredentials.Find(ctx, records, 3)
	if err != nil {
		t.Fatal(err)
	}
	get(api, true, 200)
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE room_id=1 AND user_id=3"); err != nil {
		t.Fatal(err)
	}
	get(api, true, 404)
	get(api+"?after=bad", true, 404)
}
