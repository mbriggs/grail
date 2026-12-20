package actioncable_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/mbriggs/grail/actioncable"
)

// Keep the first stream alive through unsubscribe, then reuse its identifier
// with a second subscription still live on the same connection.
func TestSubscriptionLifetimes(t *testing.T) {
	const a = `{"channel":"A"}`
	const b = `{"channel":"B"}`
	firstExited := make(chan struct{})
	firstClosed := make(chan bool, 1)
	late := make(chan error, 1)
	generation := 0
	subscribe := func(context.Context, json.RawMessage) (actioncable.Channel, error) {
		generation++
		n := generation
		if n != 1 {
			return actioncable.Channel{Stream: func(ctx context.Context, send actioncable.Transmit) error {
				return send(ctx, n)
			}}, nil
		}
		return actioncable.Channel{
			Stream: func(ctx context.Context, send actioncable.Transmit) error {
				defer close(firstExited)
				if err := send(ctx, n); err != nil {
					return err
				}
				<-ctx.Done()
				late <- send(context.WithoutCancel(ctx), "stale")
				return ctx.Err()
			},
			Close: func() {
				select {
				case <-firstExited:
					firstClosed <- true
				default:
					firstClosed <- false
				}
			},
		}, nil
	}
	s := &actioncable.Server{Connect: func(*http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Channels: map[string]actioncable.Subscribe{"A": subscribe, "B": subscribe}}, nil
	}}
	c := open(t, s)
	c.expect("welcome", "")
	for i, id := range []string{a, b, a} {
		if i == 2 {
			c.send("unsubscribe", a, "")
		}
		c.send("subscribe", id, "")
		c.expect("confirm_subscription", id)
		if got := c.expect("", id).Message; got != float64(i+1) {
			t.Fatalf("lifetime %d delivered %v", i+1, got)
		}
	}
	select {
	case joined := <-firstClosed:
		if !joined {
			t.Fatal("Close preceded stream exit")
		}
	case <-c.ctx.Done():
		t.Fatal(c.ctx.Err())
	}
	select {
	case err := <-late:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("late send: %v", err)
		}
	case <-c.ctx.Done():
		t.Fatal(c.ctx.Err())
	}
}
