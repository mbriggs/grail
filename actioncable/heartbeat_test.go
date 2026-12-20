package actioncable

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sim"
)

func TestPongDuringCommandHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		c := session{ctx: ctx, cancel: cancel, probe: make(chan struct{})}
		go c.monitorPongs(ctx, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
		c.probe <- struct{}{}
		synctest.Wait()
		commands := make(chan command)
		go c.forward(ctx, commands, command{Command: "subscribe"})
		time.Sleep(6 * time.Second)
		if ctx.Err() != nil {
			t.Fatal("disconnected during command handoff", context.Cause(ctx))
		}
		<-commands
		synctest.Wait()
		c.probe <- struct{}{}
		time.Sleep(6 * time.Second)
		if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			t.Fatal("missed unresponsive client", context.Cause(ctx))
		}
	})
}

func TestSessionCheckInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		conn := Connection{CheckInterval: time.Minute, Check: func(context.Context) error {
			calls++
			if calls == 2 {
				return ErrUnauthorized
			}
			return nil
		}}
		last := time.Now()
		for beat := 1; beat <= 40; beat++ {
			time.Sleep(3 * time.Second)
			var want error
			if beat == 40 {
				want = ErrUnauthorized
			}
			if err := conn.checkSession(t.Context(), &last); !errtree.Exact(err, want) || calls != beat/20 {
				t.Fatalf("beat %d: %d checks, error %v", beat, calls, err)
			}
		}
	})
}

func TestPongChurn(t *testing.T) {
	actors := sim.Actors{Do: func(ctx context.Context, _ sim.Step) error {
		ctx, cancel := context.WithCancelCause(ctx)
		c := session{ctx: ctx, cancel: cancel, probe: make(chan struct{})}
		done := make(chan struct{})
		replied := make(chan struct{})
		go func() {
			defer close(done)
			c.monitorPongs(ctx, func(context.Context) error { close(replied); return nil })
		}()
		c.probe <- struct{}{}
		<-replied
		cancel(nil)
		<-done
		return nil
	}}
	if err := actors.Replay(t.Context(), 100, 2); err != nil {
		t.Fatal(err)
	}
}
