package actioncable_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"grail/actioncable"
	"grail/internal/testcases"
)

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
