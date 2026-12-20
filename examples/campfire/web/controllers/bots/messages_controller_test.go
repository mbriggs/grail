package bots_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/bots"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
	_ "modernc.org/sqlite"
)

// Exercise the standalone API without browser routes, layouts or sockets.
func TestBotConversation(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	if _, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	if err := accounts.CreateBot(ctx, db, 1, accounts.BotEdit{Name: new("Bender")}); err != nil {
		t.Fatal(err)
	}
	bot, err := accounts.BotCredentials.Sole(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	bots.Register(web.NewRoutes(mux), db, 0, web.NewUploadLimit(1), os.DirFS("../.."))
	const origin = "https://campfire.example"
	client := webtest.New(t, mux, origin)
	client.Get("/session/new", 404)
	client.Get("/rooms/1/messages", 404)
	path := "/rooms/1/" + bot.Key() + "/messages"
	reply := client.Do(httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader("Hello")), 201)
	if reply.Header().Get("Location") != origin+"/rooms/1/messages/1" {
		t.Fatal("missing link to the browser conversation")
	}
	client.Do(httptest.NewRequestWithContext(t.Context(), "POST", path+"/1/boosts", strings.NewReader("👍")), 201)
	client.Do(httptest.NewRequestWithContext(t.Context(), "DELETE", path+"/1/boosts/1", nil), 204)
	client.Do(httptest.NewRequestWithContext(t.Context(), "PATCH", path+"/1", strings.NewReader("Edited")), 200)
	if !strings.Contains(client.Get(path, 200).Body.String(), "Edited") {
		t.Fatal("updated post missing from history")
	}
	client.Do(httptest.NewRequestWithContext(t.Context(), "DELETE", path+"/1", nil), 204)
}
