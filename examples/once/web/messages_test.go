package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestMessageDelivery(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	token, err := domain.SetUp(t.Context(), db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := webtest.New(t, app, origin)
	cookie := &http.Cookie{Name: "session_token", Value: token}
	client.SetCookie(cookie)
	page := client.Get("/rooms/1", 200)
	matches := regexp.MustCompile(`data-stream="([^"]+)"`).FindStringSubmatch(page.Body.String())
	if len(matches) != 2 {
		t.Fatal("missing signed stream")
	}
	req := httptest.NewRequest("GET", origin+"/cable", nil)
	req.AddCookie(cookie)
	conn, err := app.Sockets.Connect(req)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Remote.Close()
	subscribe := conn.Channels["RoomMessagesChannel"]
	ident, _ := json.Marshal(map[string]string{"signed_stream_name": matches[1]})
	for _, raw := range []string{`{}`, `{"signed_stream_name":1}`, `{"signed_stream_name":"` + matches[1] + `x"}`} {
		if _, err := subscribe(t.Context(), json.RawMessage(raw)); !errors.Is(err, actioncable.ErrReject) {
			t.Fatalf("invalid stream: %v", err)
		}
	}
	channel, err := subscribe(t.Context(), ident)
	if err != nil {
		t.Fatal(err)
	}
	defer channel.Close()
	second, err := subscribe(t.Context(), ident)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	for _, fields := range []url.Values{
		{"message[client_message_id]": {"1"}},
		{"message[body]": {"Hi", "again"}},
		{"message[body]": {"Hi"}, "message[client_message_id]": {"1", "2"}},
	} {
		fields.Set("authenticity_token", webtest.Token(t, page))
		client.Post("/rooms/1/messages", fields, 400)
	}
	post := func(status int) *httptest.ResponseRecorder {
		fields := url.Values{"authenticity_token": {webtest.Token(t, page)}, "message[body]": {"<strong>Hi</strong><script>bad()</script>"}, "message[client_message_id]": {"123"}}
		r := httptest.NewRequest("POST", "/rooms/1/messages", strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "text/vnd.turbo-stream.html")
		return client.Do(r, status)
	}
	if _, err := db.Exec("CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'broadcast failure'); END"); err != nil {
		t.Fatal(err)
	}
	post(500)
	if ok, err := domain.Messages.Exists(t.Context(), db); ok || err != nil {
		t.Fatalf("message survived: %v, %v", ok, err)
	}
	if _, err := db.Exec("DROP TRIGGER fail"); err != nil {
		t.Fatal(err)
	}
	reply := post(200)
	payload := reply.Body.Bytes()
	events, err := (cable.SQLite{DB: db}).Read(t.Context(), domain.Topic(1), 0, 2)
	if err != nil || len(events) != 1 || !bytes.Equal(events[0].Payload, payload) {
		t.Fatalf("broadcast differs: %v", err)
	}
	if !bytes.Contains(payload, []byte("<strong>Hi</strong>")) || bytes.Contains(payload, []byte("bad()")) || bytes.Contains(payload, []byte("authenticity_token")) {
		t.Fatal("unexpected markup", reply.Body.String())
	}
	// The channel is already open and the event committed. Revoke before
	// the producer reads the event. Neither replay nor resubscribe may leak it.
	if _, err := db.Exec("DELETE FROM memberships"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err = channel.Stream(ctx, func(context.Context, any) error { return errors.New("delivered after revocation") })
	if !errors.Is(err, actioncable.ErrReject) {
		t.Fatal(err)
	}
	if _, err := subscribe(ctx, ident); !errors.Is(err, actioncable.ErrReject) {
		t.Fatal(err)
	}
	client.Get("/rooms/1", 404)
	post(404)
	if _, err := db.Exec("INSERT INTO memberships(user_id,room_id,involvement) VALUES(1,1,'mentions')"); err != nil {
		t.Fatal(err)
	}
	if err := domain.SignOut(ctx, db, token); err != nil {
		t.Fatal(err)
	}
	if err := second.Stream(ctx, func(context.Context, any) error { return errors.New("delivered after logout") }); !errors.Is(err, actioncable.ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := conn.Check(ctx); !errors.Is(err, actioncable.ErrUnauthorized) {
		t.Fatal(err)
	}
}
