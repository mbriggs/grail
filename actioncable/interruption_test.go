package actioncable_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"testing"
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

type heldUpgrade struct {
	http.ResponseWriter
	held chan struct{}
}

func (w heldUpgrade) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	c := &heldWelcome{Conn: conn, held: w.held, release: make(chan struct{})}
	rw.Writer.Reset(c)
	return c, rw, nil
}

func TestDisconnectDuringWrite(t *testing.T) {
	held := make(chan struct{})
	s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{}, nil
	}}
	c := open(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.ServeHTTP(heldUpgrade{w, held}, r)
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
			c.ws.CloseNow()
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
