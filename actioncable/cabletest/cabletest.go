// Package cabletest connects to an application's Action Cable endpoint over a
// real WebSocket.
package cabletest

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mbriggs/grail/actioncable"
)

// Each step gets its own limit, longer than a default heartbeat.
const patience = 10 * time.Second

// Client is one browser connection. It never reconnects. Use it from the
// goroutine running the test.
type Client struct {
	t      testing.TB
	socket *websocket.Conn
}

// Frame is a message from the server. Type is empty for channel data, which
// arrives in Message as JSON.
type Frame struct {
	Type       string         `json:"type"`
	Reason     string         `json:"reason"`
	Identifier string         `json:"identifier"`
	Message    jsontext.Value `json:"message"`
	Reconnect  bool           `json:"reconnect"`
}

// Dial connects to an endpoint such as server.URL+"/cable" from a page on the
// same origin. Pass server.Client() from httptest, which trusts a TLS server's
// certificate, and the cookies of a signed-in user, for example from
// webtest.Session.Cookies. The first frame is "welcome", or "disconnect" if the
// application refuses the user. The connection closes when the test ends. Shut
// down the application's sockets too, since closing the server leaves them open.
func Dial(t testing.TB, client *http.Client, endpoint string, cookies ...*http.Cookie) *Client {
	t.Helper()
	origin, err := url.Parse(endpoint)
	if err != nil || origin.Host == "" || origin.Scheme != "http" && origin.Scheme != "https" {
		t.Fatalf("cabletest: invalid endpoint %q", endpoint)
	}
	header := http.Header{"Origin": {origin.Scheme + "://" + origin.Host}}
	request := http.Request{Header: header}
	for _, c := range cookies {
		if c.Secure && origin.Scheme == "http" {
			t.Fatalf("cabletest: a browser would not send the secure cookie %q over HTTP", c.Name)
		}
		request.AddCookie(c)
	}
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	socket, response, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{ //nolint:bodyclose // Dial closes it.
		HTTPClient: client, HTTPHeader: header, Subprotocols: []string{actioncable.Protocol},
	})
	if err != nil {
		status := "no response"
		if response != nil {
			status = response.Status
		}
		t.Fatalf("cabletest: connect to %s: %v (%s)", endpoint, err, status)
	}
	// The server may already have closed the connection.
	t.Cleanup(func() { _ = socket.CloseNow() })
	if socket.Subprotocol() != actioncable.Protocol {
		t.Fatalf("cabletest: %s did not accept the %s protocol", endpoint, actioncable.Protocol)
	}
	socket.SetReadLimit(-1) // Browsers have no small limit on a message.
	return &Client{t: t, socket: socket}
}

// Read returns the next frame in the order the server sent it. It skips only
// heartbeats. The test fails if nothing arrives within ten seconds.
func (c *Client) Read() Frame {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), patience)
	defer cancel()
	for {
		data, err := c.receive(ctx)
		if err != nil {
			c.t.Fatalf("cabletest: read: %v", err)
		}
		var frame Frame
		if err := json.Unmarshal(data, &frame); err != nil {
			c.t.Fatalf("cabletest: invalid frame: %v", err)
		}
		if frame.Type != "ping" {
			return frame
		}
	}
}

// receive reports a passed deadline as one. The socket closes when time runs out, and a
// read that starts after that only says so.
func (c *Client) receive(ctx context.Context) ([]byte, error) {
	_, data, err := c.socket.Read(ctx)
	if errors.Is(err, net.ErrClosed) && ctx.Err() != nil {
		err = ctx.Err()
	}
	return data, err
}

// AssertClosed checks that the server ends the connection normally without
// sending anything else. Read a "disconnect" frame first.
func (c *Client) AssertClosed() {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), patience)
	defer cancel()
	for {
		data, err := c.receive(ctx)
		if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			return
		}
		if err != nil {
			c.t.Fatalf("cabletest: connection did not close normally: %v", err)
		}
		var frame Frame
		if json.Unmarshal(data, &frame) != nil || frame.Type != "ping" {
			c.t.Fatalf("cabletest: got another frame before the connection closed: %s", data)
		}
	}
}

// Subscribe asks for a channel. The identifier is a JSON object such as
// {"channel":"Stock"}, and the server repeats it exactly in every frame for this
// subscription. Read the reply, which is "confirm_subscription" or
// "reject_subscription". Another subscription's message can arrive first.
func (c *Client) Subscribe(identifier string) {
	c.t.Helper()
	c.send(command{Command: "subscribe", Identifier: identifier})
}

// Unsubscribe leaves a channel. The server sends no confirmation.
func (c *Client) Unsubscribe(identifier string) {
	c.t.Helper()
	c.send(command{Command: "unsubscribe", Identifier: identifier})
}

// Perform calls a channel's action. Fields may be nil.
func (c *Client) Perform(identifier, action string, fields map[string]any) {
	c.t.Helper()
	data := map[string]any{}
	for name, value := range fields {
		data[name] = value
	}
	data["action"] = action
	raw, err := json.Marshal(data, json.Deterministic(true))
	if err != nil {
		c.t.Fatalf("cabletest: encode %s: %v", action, err)
	}
	c.send(command{Command: "message", Identifier: identifier, Data: string(raw)})
}

type command struct {
	Command    string `json:"command"`
	Identifier string `json:"identifier"`
	Data       string `json:"data,omitzero"`
}

func (c *Client) send(value command) {
	c.t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		c.t.Fatalf("cabletest: encode %s: %v", value.Command, err)
	}
	ctx, cancel := context.WithTimeout(c.t.Context(), patience)
	defer cancel()
	if err := c.socket.Write(ctx, websocket.MessageText, data); err != nil {
		c.t.Fatalf("cabletest: %s: %v", value.Command, err)
	}
}
