package cabletest_test

import (
	"context"
	"encoding/json/jsontext"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/actioncable/cabletest"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

const session web.SessionCookie = "session_token"

func echo() *actioncable.Server {
	return &actioncable.Server{
		Heartbeat: time.Millisecond, // Every read crosses heartbeats.
		Connect: func(r *http.Request) (actioncable.Connection, error) {
			if session.Token(r) != "ada" {
				return actioncable.Connection{}, actioncable.ErrUnauthorized
			}
			return actioncable.Connection{Channels: map[string]actioncable.Subscribe{
				"Echo": func(context.Context, jsontext.Value) (actioncable.Channel, error) {
					return actioncable.Channel{Actions: map[string]actioncable.Action{
						"say": func(_ context.Context, data jsontext.Value) (any, error) { return data, nil },
					}}, nil
				},
				"Private": func(context.Context, jsontext.Value) (actioncable.Channel, error) {
					return actioncable.Channel{}, actioncable.ErrReject
				},
			}}, nil
		},
	}
}

// Secure cookies only reach the socket when the session and the server share
// an HTTPS origin.
func TestClient(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]func(http.Handler) *httptest.Server{"http": httptest.NewServer, "https": httptest.NewTLSServer} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sockets := echo()
			mux := http.NewServeMux()
			mux.Handle("GET /cable", sockets)
			server := start(mux)
			defer server.Close()
			defer func() {
				if err := sockets.Shutdown(context.WithoutCancel(t.Context())); err != nil {
					t.Error(err)
				}
			}()
			guest := cabletest.Dial(t, server.Client(), server.URL+"/cable")
			if f := guest.Read(); f.Type != "disconnect" || f.Reason != "unauthorized" || f.Reconnect {
				t.Fatal(f)
			}
			guest.AssertClosed()
			customer := webtest.New(t, mux, server.URL)
			customer.SetSession(session, "ada")
			socket := cabletest.Dial(t, server.Client(), server.URL+"/cable", customer.Cookies("/cable")...)
			if f := socket.Read(); f.Type != "welcome" {
				t.Fatal(f)
			}
			const private, room = `{"channel":"Private"}`, `{"channel":"Echo","room":7}`
			socket.Subscribe(private)
			if f := socket.Read(); f.Type != "reject_subscription" || f.Identifier != private {
				t.Fatal(f)
			}
			socket.Subscribe(room)
			if f := socket.Read(); f.Type != "confirm_subscription" || f.Identifier != room {
				t.Fatal(f)
			}
			socket.Perform(room, "say", map[string]any{"text": "hello"})
			if f := socket.Read(); f.Type != "" || f.Identifier != room || string(f.Message) != `{"action":"say","text":"hello"}` {
				t.Fatal(f.Type, f.Identifier, string(f.Message))
			}
			// The server ignores actions on a channel this client left.
			socket.Unsubscribe(room)
			socket.Subscribe(room)
			if f := socket.Read(); f.Type != "confirm_subscription" {
				t.Fatal(f)
			}
		})
	}
}
