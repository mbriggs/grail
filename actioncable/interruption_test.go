package actioncable_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/internal/testcases"
)

// Hold the welcome write after it reaches the peer. The client can respond
// before Write returns. Let the server's cancellation reach the transport
// before letting the writer finish.
type heldWelcome struct {
	net.Conn
	held    chan struct{}
	release chan struct{}
	once    sync.Once
}

func (c *heldWelcome) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err == nil && bytes.Contains(p, []byte("welcome")) {
		close(c.held)
		<-c.release
	}
	return n, err
}

func (c *heldWelcome) SetWriteDeadline(d time.Time) error {
	err := c.Conn.SetWriteDeadline(d)
	c.once.Do(func() { close(c.release) })
	return err
}

func (c *heldWelcome) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { close(c.release) })
	return err
}

type wrappedUpgrade struct {
	http.ResponseWriter
	wrap func(net.Conn) net.Conn
}

func (w wrappedUpgrade) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	c := w.wrap(conn)
	rw.Writer.Reset(c)
	return c, rw, nil
}

func TestDisconnectDuringWrite(t *testing.T) {
	held := make(chan struct{})
	s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{}, nil
	}}
	c := open(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.ServeHTTP(wrappedUpgrade{w, func(conn net.Conn) net.Conn {
			return &heldWelcome{Conn: conn, held: held, release: make(chan struct{})}
		}}, r)
	}))
	c.expect("welcome", "")
	select {
	case <-held:
	case <-c.ctx.Done():
		t.Fatal("welcome write did not reach the transport barrier")
	}
	c.send("subscribe", "", "")
	f := c.expect("disconnect", "")
	if f.Reason != "invalid_request" || f.Reconnect == nil || *f.Reconnect {
		t.Fatal(f)
	}
}

// Make shutdown cancel the session inside each callback, immediately
// before the server would otherwise write a normal protocol frame.
func TestShutdownDuringCallback(t *testing.T) {
	runCase := testcases.Expect(t, 4)
	for _, stage := range []string{"connect", "check", "subscribe", "action"} {
		runCase(stage, func(t *testing.T) {
			entered := make(chan struct{})
			block := func(ctx context.Context) {
				close(entered)
				<-ctx.Done()
			}
			s := &actioncable.Server{Connect: func(r *http.Request) (actioncable.Connection, error) {
				conn := actioncable.Connection{Channels: map[string]actioncable.Subscribe{
					"Chat": func(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
						if stage == "subscribe" {
							block(ctx)
						}
						return actioncable.Channel{Actions: map[string]actioncable.Action{
							"receive": func(ctx context.Context, _ json.RawMessage) (any, error) {
								block(ctx)
								return "late", nil
							},
						}}, nil
					},
				}}
				switch stage {
				case "connect":
					block(r.Context())
				case "check":
					conn.Check = func(ctx context.Context) error { block(ctx); return nil }
				}
				return conn, nil
			}}
			if stage == "check" {
				s.Heartbeat = time.Millisecond
			}
			c := open(t, s)
			if stage != "connect" {
				c.expect("welcome", "")
			}
			const id = `{"channel":"Chat"}`
			if stage == "subscribe" || stage == "action" {
				c.send("subscribe", id, "")
			}
			if stage == "action" {
				c.expect("confirm_subscription", id)
				c.send("message", id, "{}")
			}
			select {
			case <-entered:
			case <-c.ctx.Done():
				t.Fatal(c.ctx.Err())
			}
			done := make(chan error, 1)
			go func() { done <- s.Shutdown(c.ctx) }()
			f := c.expect("disconnect", "")
			if f.Reason != "server_restart" || f.Reconnect == nil || !*f.Reconnect {
				t.Fatal(f)
			}
			closeSocket(t, c.ws)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Revocation happens while a sibling is still unwinding. A producer
// ignoring cancellation must not be able to publish another value.
func TestRevokedStream(t *testing.T) {
	const id = `{"channel":"Chat"}`
	s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{
			"Chat": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Stream: actioncable.Streams(
					func(ctx context.Context, send actioncable.Transmit) error {
						<-ctx.Done()
						return send(ctx, "late")
					},
					func(context.Context, actioncable.Transmit) error { return actioncable.ErrReject },
				)}, nil
			},
		}}, nil
	}}
	c := open(t, s)
	c.expect("welcome", "")
	c.send("subscribe", id, "")
	c.expect("confirm_subscription", id)
	c.expect("reject_subscription", id)
}

func TestChannelClosePanic(t *testing.T) {
	done := make(chan struct{})
	s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{
			"Bad": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Close: func() { panic("private") }}, nil
			},
			"Other": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Close: func() { close(done) }}, nil
			},
		}}, nil
	}}
	c := open(t, s)
	c.expect("welcome", "")
	const bad = `{"channel":"Bad"}`
	for _, id := range []string{bad, `{"channel":"Other"}`} {
		c.send("subscribe", id, "")
		c.expect("confirm_subscription", id)
	}
	c.send("unsubscribe", bad, "")
	f := c.expect("disconnect", "")
	if f.Reconnect == nil || *f.Reconnect {
		t.Fatal(f)
	}
	select {
	case <-done:
	case <-c.ctx.Done():
		t.Fatal("missed sibling cleanup")
	}
}

func TestCallbackPanic(t *testing.T) {
	runCase := testcases.Expect(t, 6)
	for _, stage := range []string{"connect", "check", "subscribe", "action", "close", "cleanup"} {
		runCase(stage, func(t *testing.T) {
			const id = `{"channel":"Chat"}`
			closed := make(chan struct{})
			s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
				if stage == "connect" {
					panic("private")
				}
				conn := actioncable.Connection{
					Close: func() {
						close(closed)
						if stage == "close" {
							panic("private")
						}
					},
					Channels: map[string]actioncable.Subscribe{
						"Chat": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
							if stage == "subscribe" {
								panic("private")
							}
							ch := actioncable.Channel{Actions: map[string]actioncable.Action{
								"receive": func(context.Context, json.RawMessage) (any, error) {
									if stage == "cleanup" {
										return nil, errors.New("temporary")
									}
									panic("private")
								},
							}}
							if stage == "cleanup" {
								ch.Close = func() { panic("private") }
							}
							return ch, nil
						},
					},
				}
				if stage == "check" {
					conn.Check = func(context.Context) error { panic("private") }
				}
				return conn, nil
			}}
			if stage == "check" {
				s.Heartbeat = time.Millisecond
			}
			c := open(t, s)
			if stage != "connect" {
				c.expect("welcome", "")
			}
			if stage == "subscribe" || stage == "action" || stage == "cleanup" {
				c.send("subscribe", id, "")
			}
			if stage == "action" || stage == "cleanup" {
				c.expect("confirm_subscription", id)
				c.send("message", id, "{}")
			}
			if stage == "close" {
				c.send("unknown", id, "")
			}
			f := c.expect("disconnect", "")
			if f.Reconnect == nil || *f.Reconnect || f.Reason != "remote" {
				t.Fatal(f)
			}
			if stage != "connect" {
				select {
				case <-closed:
				default:
					t.Fatal("disconnect before connection cleanup")
				}
			}
			closeSocket(t, c.ws)
			if err := s.Shutdown(c.ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type pipeUpgrade struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w pipeUpgrade) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

type blockedSocket struct {
	net.Conn
	reading, writing, readExit chan struct{}
}

func (c *blockedSocket) Read(p []byte) (int, error) {
	close(c.reading)
	defer close(c.readExit)
	return c.Conn.Read(p)
}

func (c *blockedSocket) Write(p []byte) (int, error) {
	close(c.writing)
	return c.Conn.Write(p)
}

// A peer that never consumes even the welcome frame must not hold shutdown
// until the normal five-second write timeout. No wall-clock sleeps or TCP buffers.
func TestShutdownBlockedSocket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, peer := net.Pipe()
		defer testcases.Close(t, peer)
		conn := &blockedSocket{server, make(chan struct{}), make(chan struct{}), make(chan struct{})}
		req := upgradeRequest(t)
		s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) { return actioncable.Connection{}, nil }}
		go s.ServeHTTP(pipeUpgrade{httptest.NewRecorder(), conn}, req)
		<-conn.reading
		<-conn.writing
		synctest.Wait()
		start := time.Now()
		if err := s.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != 250*time.Millisecond {
			t.Fatalf("stalled write shutdown took %v", elapsed)
		}
		select {
		case <-conn.readExit:
		default:
			t.Fatal("shutdown returned with a blocked reader")
		}
	})
}

func upgradeRequest(t testing.TB) *http.Request {
	req := httptest.NewRequestWithContext(t.Context(), "GET", "http://example.org/cable", nil)
	req.Header.Set("Origin", "http://example.org")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Protocol", actioncable.Protocol)
	return req
}

func TestRejectedUpgradeShutdown(t *testing.T) {
	for _, name := range []string{"extended CONNECT", "no hijacker"} {
		t.Run(name, func(t *testing.T) {
			s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
				t.Error("authenticated without a transport")
				return actioncable.Connection{}, nil
			}}
			req := upgradeRequest(t)
			if name == "extended CONNECT" {
				req.Method = http.MethodConnect
				req.Proto, req.ProtoMajor, req.ProtoMinor = "HTTP/2.0", 2, 0
				req.Header.Del("Connection")
				req.Header.Del("Upgrade")
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, req)
			if name == "extended CONNECT" && w.Code < 400 {
				t.Fatal(w.Code)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if err := s.Shutdown(ctx); err != nil {
				t.Fatal(err)
			}
			w = httptest.NewRecorder()
			s.ServeHTTP(w, upgradeRequest(t))
			if w.Code != http.StatusServiceUnavailable {
				t.Fatal(w.Code)
			}
		})
	}
}
