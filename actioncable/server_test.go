package actioncable_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/internal/errtree"
)

type client struct {
	t   *testing.T
	ctx context.Context //nolint:containedctx // The fixture cancels socket reads at test cleanup.
	ws  *websocket.Conn
}

func closeSocket(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	if err := ws.CloseNow(); err != nil && !errors.Is(err, net.ErrClosed) {
		t.Errorf("close client WebSocket: %v", err)
	}
}

func open(t *testing.T, s http.Handler) client {
	t.Helper()
	server := httptest.NewServer(s)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	ws, _, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {server.URL}}, Subprotocols: []string{actioncable.Protocol, "actioncable-unsupported"}})
	t.Cleanup(func() {
		cancel()
		if ws != nil {
			closeSocket(t, ws)
		}
		server.Close()
	})
	if err != nil || ws.Subprotocol() != actioncable.Protocol {
		t.Fatal(err)
	}
	return client{t, ctx, ws}
}
func (c client) send(cmd, id, data string) {
	c.t.Helper()
	if err := wsjson.Write(c.ctx, c.ws, map[string]string{"command": cmd, "identifier": id, "data": data}); err != nil {
		c.t.Fatal(err)
	}
}

type frame struct {
	Message                  any
	Reconnect                *bool
	Type, Identifier, Reason string
}

func (c client) expect(kind, id string) frame {
	c.t.Helper()
	var f frame
	if err := wsjson.Read(c.ctx, c.ws, &f); err != nil {
		c.t.Fatal(err)
	}
	if f.Type != kind || f.Identifier != id {
		c.t.Fatalf("want %q %q, got %+v", kind, id, f)
	}
	return f
}

func TestLifecycle(t *testing.T) {
	var started, closed, stopped atomic.Int32
	const id = `{ "room_id":7, "channel":"Chat" }`
	const other = `{"channel":"Chat","room_id":8}`
	done := make(chan struct{})
	s := &actioncable.Server{MaxSubscriptions: 1, Connect: func(r *http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Close: func() { close(done) }, Channels: map[string]actioncable.Subscribe{
			"Chat": func(ctx context.Context, params json.RawMessage) (actioncable.Channel, error) {
				started.Add(1)
				return actioncable.Channel{
					Close: func() {
						if ctx.Err() == nil {
							t.Error("not canceled")
						}
						closed.Add(1)
					},
					Stream: func(ctx context.Context, send actioncable.Transmit) error {
						defer stopped.Add(1)
						if err := send(ctx, "ready"); err != nil {
							return err
						}
						<-ctx.Done()
						return ctx.Err()
					},
					Actions: map[string]actioncable.Action{
						"receive": func(ctx context.Context, data json.RawMessage) (any, error) { return data, nil },
						"leave":   func(ctx context.Context, data json.RawMessage) (any, error) { return nil, actioncable.ErrReject },
					},
				}, nil
			},
		}}, nil
	}}
	c := open(t, s)
	c.expect("welcome", "")
	c.send("subscribe", id, "")
	c.expect("confirm_subscription", id)
	if c.expect("", id).Message != "ready" {
		t.Fatal("no initial message")
	}
	c.send("subscribe", id, "")
	c.send("subscribe", other, "")
	c.expect("reject_subscription", other)
	c.send("message", other, `{"ignored":true}`)
	c.send("message", id, `{"action":"Close"}`)
	c.send("message", id, `{"text":"hello"}`)
	if c.expect("", id).Message.(map[string]any)["text"] != "hello" {
		t.Fatal("receive")
	}
	c.send("unsubscribe", id, "")
	c.send("unsubscribe", id, "")
	c.send("subscribe", id, "")
	c.expect("confirm_subscription", id)
	c.expect("", id)
	c.send("message", id, `{"action":"leave"}`)
	c.expect("reject_subscription", id)
	c.send("subscribe", other, "")
	c.expect("confirm_subscription", other)
	c.expect("", other)
	closeSocket(t, c.ws)
	select {
	case <-done:
	case <-c.ctx.Done():
		t.Fatal(c.ctx.Err())
	}
	if started.Load() != 3 || stopped.Load() != 3 || closed.Load() != 3 {
		t.Fatal(started.Load(), stopped.Load(), closed.Load())
	}
}

func TestOriginAndProtocol(t *testing.T) {
	var calls atomic.Int32
	s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		calls.Add(1)
		return actioncable.Connection{}, nil
	}}
	server := httptest.NewServer(s)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, origins := range [][]string{nil, {"null"}, {"https://elsewhere.test"}, {server.URL, server.URL}, {strings.Replace(server.URL, "http:", "https:", 1)}} {
		ws, res, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": origins}, Subprotocols: []string{actioncable.Protocol}})
		if ws != nil {
			closeSocket(t, ws)
		}
		if err == nil || res == nil || res.StatusCode != 403 {
			t.Fatal("expected forbidden Origin", origins, res, err)
		}
	}
	ws, _, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {server.URL}}, Subprotocols: []string{"unknown"}})
	if err != nil {
		t.Fatal(err)
	}
	defer closeSocket(t, ws)
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusProtocolError || calls.Load() != 0 {
		t.Fatal(err, calls.Load())
	}
}

func TestDisconnect(t *testing.T) {
	for _, reason := range []string{"unauthorized", "invalid_request", "server_restart"} {
		t.Run(reason, func(t *testing.T) {
			s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
				if reason == "unauthorized" {
					return actioncable.Connection{}, actioncable.ErrUnauthorized
				}
				return actioncable.Connection{}, nil
			}}
			c := open(t, s)
			done := make(chan error, 1)
			if reason != "unauthorized" {
				c.expect("welcome", "")
			}
			switch reason {
			case "server_restart":
				go func() { done <- s.Shutdown(c.ctx) }()
			case "invalid_request":
				c.send("subscribe", "", "")
			}
			f := c.expect("disconnect", "")
			if f.Reason != reason || f.Reconnect == nil || *f.Reconnect != (reason == "server_restart") {
				t.Fatal(f)
			}
			if _, _, err := c.ws.Read(c.ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				t.Fatal(err)
			}
			if reason == "server_restart" {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Shutdown(c.ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestHeartbeat(t *testing.T) {
	checks := 0
	c := open(t, &actioncable.Server{Heartbeat: 20 * time.Millisecond, Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Check: func(context.Context) error {
			checks++
			if checks > 1 {
				return actioncable.ErrUnauthorized
			}
			return nil
		}}, nil
	}})
	c.expect("welcome", "")
	if ts, ok := c.expect("ping", "").Message.(float64); !ok || ts <= 0 {
		t.Fatal(ts)
	}
	if f := c.expect("disconnect", ""); f.Reason != "unauthorized" || f.Reconnect == nil || *f.Reconnect {
		t.Fatal(f)
	}
}

func TestRejectedChannelCleanup(t *testing.T) {
	var closes atomic.Int32
	c := open(t, &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{
			"Private": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{
					Close: func() { closes.Add(1) },
					Actions: map[string]actioncable.Action{"receive": func(context.Context, json.RawMessage) (any, error) {
						t.Error("executed rejected action")
						return nil, nil
					}},
				}, actioncable.ErrReject
			},
		}}, nil
	}})
	c.expect("welcome", "")
	const id = `{"channel":"Private"}`
	for range 2 {
		c.send("subscribe", id, "")
		c.expect("reject_subscription", id)
		c.send("message", id, "{}")
	}
	c.send("subscribe", "bad json", "")
	c.expect("reject_subscription", "bad json")
	if closes.Load() != 2 {
		t.Fatal(closes.Load())
	}
}

func TestBlockedStreamShutdown(t *testing.T) {
	stopped := make(chan struct{})
	s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{
			"Room": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Stream: func(ctx context.Context, send actioncable.Transmit) error {
					defer close(stopped)
					<-ctx.Done()
					return send(ctx, "late")
				}}, nil
			},
		}}, nil
	}}
	c := open(t, s)
	c.expect("welcome", "")
	const id = `{"channel":"Room"}`
	c.send("subscribe", id, "")
	c.expect("confirm_subscription", id)
	done := make(chan error, 1)
	go func() { done <- s.Shutdown(c.ctx) }()
	c.expect("disconnect", "")
	closeSocket(t, c.ws)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("stream still running")
	}
}

func TestInvalidInput(t *testing.T) {
	for _, data := range [][]byte{[]byte("not json"), []byte(`{"command":"bogus","identifier":"x"}`), []byte(`{"command":"bogus","command":"subscribe","identifier":"x"}`), {0xff}} {
		c := open(t, &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) { return actioncable.Connection{}, nil }})
		c.expect("welcome", "")
		if err := c.ws.Write(c.ctx, websocket.MessageText, data); err != nil {
			t.Fatal(err)
		}
		if f := c.expect("disconnect", ""); f.Reason != "invalid_request" || f.Reconnect == nil || *f.Reconnect {
			t.Fatal(f)
		}
		closeSocket(t, c.ws)
	}
}

func TestStreams(t *testing.T) {
	for _, failure := range []string{"reject", "panic"} {
		t.Run(failure, func(t *testing.T) {
			started, stopped := make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			streams := actioncable.Streams(
				func(ctx context.Context, send actioncable.Transmit) error {
					close(started)
					defer close(stopped)
					<-ctx.Done()
					return ctx.Err()
				},
				func(ctx context.Context, send actioncable.Transmit) error {
					<-started
					if failure == "panic" {
						panic("bad producer")
					}
					return actioncable.ErrReject
				})
			err := streams(ctx, nil)
			if err == nil || ctx.Err() != nil || failure == "reject" && !errtree.Exact(err, actioncable.ErrReject) {
				t.Fatalf("stream returned %v, parent %v", err, ctx.Err())
			}
			select {
			case <-stopped:
			default:
				t.Fatal("returned before sibling cleanup")
			}
		})
	}
}

func TestUnresponsiveShutdown(t *testing.T) {
	s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) { return actioncable.Connection{}, nil }}
	c := open(t, s)
	c.expect("welcome", "")
	// Leave the socket open without reading the disconnect or replying to Close.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestProxyLiteralOrigin(t *testing.T) {
	const origin = "https://[::1]:8443"
	s := &actioncable.Server{Origin: origin, Connect: func(*http.Request) (actioncable.Connection, error) { return actioncable.Connection{}, nil }}
	srv := httptest.NewServer(s)
	defer srv.Close()
	for _, tc := range []struct {
		value string
		allow bool
	}{{origin, true}, {"https://1:8443", false}} {
		ws, res, err := websocket.Dial(t.Context(), srv.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {tc.value}}, Subprotocols: []string{actioncable.Protocol}})
		if ws != nil {
			closeSocket(t, ws)
		}
		if res != nil && res.Body != nil {
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		}
		if tc.allow != (err == nil) {
			t.Errorf("origin %q: %v", tc.value, err)
		}
	}
}

func TestHTTP2RequiresUpgrade(t *testing.T) {
	var connected atomic.Bool
	s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		connected.Store(true)
		return actioncable.Connection{}, nil
	}}
	server := httptest.NewUnstartedServer(s)
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", server.URL)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if resp.ProtoMajor != 2 || resp.StatusCode != http.StatusUpgradeRequired || connected.Load() {
		t.Fatalf("%s %s, connected=%v", resp.Proto, resp.Status, connected.Load())
	}
}
