package rooms_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/rooms"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestRoomTimelineInheritsSession(t *testing.T) {
	app := controllertest.New(t)
	token, err := accounts.SetUp(t.Context(), app.DB, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	streams, err := signed.New[int64]("room/messages", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resources("rooms", "room", rooms.Timeline(app, streams, 0, ""))
	forms := web.FormProtection{SessionCookie: controllers.SessionCookie}
	client := webtest.New(t, forms.Handler(mux), "http://campfire.example")
	client.Get("/rooms/1", 302)
	client.SetCookie(&http.Cookie{Name: "session_token", Value: token, Path: "/"})
	page := client.Get("/rooms/1", 200).Body.String()
	for _, want := range []string{"All Talk", "/rooms/1/messages", "/searches"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
}
