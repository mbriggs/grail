package web_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBotBoosts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	if err := accounts.CreateBot(ctx, records, 1, accounts.BotEdit{Name: new("Bender")}); err != nil {
		t.Fatal(err)
	}
	bot, err := accounts.BotCredentials.Find(ctx, records, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(t.Context(), `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'Hi','a',1),(2,1,'Hi','b',2);
INSERT INTO boosts(message_id,booster_id,content,created_at) VALUES(1,1,'original',3)`); execErr != nil {
		t.Fatal(execErr)
	}
	pool, calls := testdb.SQLiteQueries(t, db)
	app, err := web.Routes(sqlite.Wrap(pool))
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := webtest.New(t, app, origin)
	const api = "/rooms/1/bot/messages/1/boosts"
	path := "/rooms/1/" + bot.Key() + "/messages/1/boosts"
	send := func(method, target, text string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(text))
		req.Header.Set("Authorization", "Bearer "+bot.Key())
		return client.Do(req, code)
	}
	client.Do(httptest.NewRequestWithContext(t.Context(), "POST", api, nil), 303)
	client.Do(httptest.NewRequestWithContext(t.Context(), "DELETE", api+"/1", nil), 303)
	client.Do(httptest.NewRequestWithContext(t.Context(), "POST", "/rooms/1/1-/messages/1/boosts", strings.NewReader("human")), 303)
	send("POST", api, strings.Repeat("x", 17), 422)
	send("POST", api, "", 422)
	send("POST", api, "  ", 422)
	send("POST", api, "bad\xff", 400)
	for _, target := range []string{"/rooms/1/bot/messages/2/boosts", "/rooms/1/bot/messages/999/boosts"} {
		calls()
		body := &onRead{strings.NewReader("bad\xff"), func() { t.Error("read a boost before finding the room's message") }}
		req := httptest.NewRequestWithContext(t.Context(), "POST", target, body)
		req.Header.Set("Authorization", "Bearer "+bot.Key())
		client.Do(req, 404)
		if n := calls(); n != 2 {
			t.Fatalf("missing target used %d calls, want credential and message access", n)
		}
		send("POST", target, "", 404)
	}
	send("POST", "/rooms/1/bot/messages/2/boosts", "wrong room", 404)
	send("DELETE", api+"/1", "", 404)
	if _, execErr := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE room_id=2 AND user_id=3"); execErr != nil {
		t.Fatal(execErr)
	}
	send("POST", "/rooms/2/bot/messages/2/boosts", "revoked", 404)
	result := client.Do(httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader("👀")), 201)
	var boost struct {
		CreatedAt time.Time `json:"created_at"`
		Booster   struct {
			Name, Role string
			Avatar     string `json:"avatar_url"`
			ID         int64
		}
		Content string
		Message struct {
			URL string
			ID  int64
		}
		ID int64
	}
	if decodeErr := json.Unmarshal(result.Body.Bytes(), &boost); decodeErr != nil || boost.ID != 2 || boost.CreatedAt.IsZero() || boost.Content != "👀" || boost.Booster.ID != 3 || boost.Booster.Name != "Bender" || boost.Booster.Role != "bot" || boost.Message.ID != 1 || boost.Message.URL != origin+"/rooms/1/messages/1" {
		t.Fatal(boost, decodeErr)
	}
	if !strings.HasPrefix(boost.Booster.Avatar, origin+"/users/") || !strings.Contains(boost.Booster.Avatar, "/avatar?v=i") {
		t.Fatalf("unexpected booster avatar %q", boost.Booster.Avatar)
	}
	checkStored := func() {
		t.Helper()
		saved, findErr := chat.Boosts.Find(ctx, records, boost.ID)
		if findErr != nil || saved.Content != boost.Content || saved.MessageID != 1 || saved.BoosterID != 3 ||
			!boost.CreatedAt.Equal(time.UnixMicro(saved.CreatedAt).Truncate(time.Millisecond)) {
			t.Fatalf("boost reply %+v differs from stored row %+v: %v", boost, saved, findErr)
		}
	}
	checkStored()
	send("DELETE", "/rooms/2/bot/messages/1/boosts/2", "", 404)
	send("DELETE", api+"/2", "", 204)
	send("DELETE", api+"/2", "", 404)
	text := send("POST", api, "Looks good", 201)
	if decodeErr := json.Unmarshal(text.Body.Bytes(), &boost); decodeErr != nil || boost.Content != "Looks good" {
		t.Fatal(boost, decodeErr)
	}
	checkStored()
	send("DELETE", fmt.Sprintf("%s/%d", api, boost.ID), "", 204)
	body := &onRead{strings.NewReader("stale"), func() {
		if resetBotKeyErr := accounts.ResetBotKey(ctx, records, 1, 3); resetBotKeyErr != nil {
			t.Fatal(resetBotKeyErr)
		}
	}}
	client.Do(httptest.NewRequestWithContext(t.Context(), "POST", path, body), 403)
	if body.before != nil {
		t.Fatal("did not race key rotation")
	}
	events, err := (cable.Log{DB: records}).Read(ctx, chat.Topic(1), 0, 10)
	if err != nil || len(events) != 4 || !bytes.Contains(events[0].Payload, []byte("👀")) || !bytes.Contains(events[1].Payload, []byte(`target="boost_2"`)) {
		t.Fatalf("unexpected boost events (%d): %v", len(events), err)
	}
	post, err := (chat.BoostTarget{MessageID: 1, Viewer: 1}).List(ctx, records)
	if err != nil || len(post.Boosts) != 1 || post.Boosts[0].Body.Text != "original" {
		t.Fatal(post, err)
	}
}
