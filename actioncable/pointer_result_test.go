package actioncable

import (
	"context"
	"testing"
)

func TestPointerStreamControls(t *testing.T) {
	for _, reply := range []any{&StopAllStreams{}, &StreamChange{Name: "source"}} {
		ctx, cancel := context.WithCancel(context.Background())
		sub := &subscription{ctx: ctx, cancel: cancel}
		sub.start("source", func(ctx context.Context, _ Transmit) error { <-ctx.Done(); return ctx.Err() }, make(chan event))
		c := &session{}
		if err := c.respond(sub, reply); err != nil {
			t.Fatal(err)
		}
		if len(sub.sources) != 0 {
			t.Fatal("pointer control left producer running")
		}
		cancel()
	}
}
