package web_test

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestServerRestart(t *testing.T) {
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	t.Setenv("GRAIL_ENV", "production")
	t.Setenv("GRAIL_ALLOWED_HOSTS", "campfire.example")
	t.Setenv("GRAIL_TRUSTED_PROXIES", "10.0.0.0/8")
	for _, secret := range []string{"", "short"} {
		t.Setenv("SECRET_KEY_BASE", secret)
		if _, err := web.Routes(records); err == nil || !strings.Contains(err.Error(), "SECRET_KEY_BASE") {
			t.Errorf("accepted missing or short production secret, err=%v", err)
		}
	}
	start := func() *web.Application {
		t.Helper()
		app, err := web.Routes(records)
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	t.Setenv("SECRET_KEY_BASE", strings.Repeat("a", 64))
	app := start()
	client := webtest.New(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.ServeHTTP(w, r)
	}), "https://campfire.example")
	client.SetSession(controllers.SessionCookie, token)
	stream := streamID(signedRoom(t, client.Get("/rooms/1", 200).Body.String()))
	const path = "/account/bots/new"
	fields := url.Values{"authenticity_token": {client.GetToken(path)}, "user[name]": {"Bot"}}
	bad := webtest.File{Field: "user[avatar]", Name: "bad.png", Data: []byte("invalid")}
	client.Do(webtest.Multipart(t, "/account/bots", fields, bad), 302)

	app = start()
	if !strings.Contains(client.Get(path, 200).Body.String(), "Avatar is too large") {
		t.Error("lost the alert across restart")
	}
	if strings.Contains(client.Get(path, 200).Body.String(), "Avatar is too large") {
		t.Error("replayed the alert")
	}
	subscribe := socketFor(t, app, token).Channels["RoomMessagesChannel"]
	ch, err := subscribe(t.Context(), stream)
	if err != nil {
		t.Fatal("could not reconnect after restart", err)
	}
	ch.Close()
	t.Setenv("SECRET_KEY_BASE", strings.Repeat("b", 64))
	rotated := socketFor(t, start(), token).Channels["RoomMessagesChannel"]
	if _, err := rotated(t.Context(), stream); !errors.Is(err, actioncable.ErrReject) {
		t.Error("accepted stream after key change", err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1 AND room_id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := subscribe(t.Context(), stream); !errors.Is(err, actioncable.ErrReject) {
		t.Error("accepted stream after revocation", err)
	}
}
