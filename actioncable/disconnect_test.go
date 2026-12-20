package actioncable

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"

	"github.com/mbriggs/grail/internal/errtree"
)

func TestTerminalDisconnectWins(t *testing.T) {
	for _, terminal := range []error{ErrUnauthorized, errInvalid, errStop, errCallbackPanic} {
		for _, retry := range []error{errRemote, errRestart} {
			wrapped := fmt.Errorf("channel: %w", terminal)
			for _, got := range []error{disconnectCause(wrapped, retry), disconnectCause(retry, wrapped)} {
				if !errors.Is(got, terminal) {
					t.Fatalf("lost %v to %v", terminal, got)
				}
			}
		}
	}
}

func TestBlockedStreamRevocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		revoke := make(chan struct{})
		stopped := make(chan error, 1)
		s := &subscription{ctx: ctx}
		s.channel.Stream = Streams(
			func(ctx context.Context, send Transmit) error {
				err := send(ctx, "held")
				stopped <- err
				return err
			},
			func(context.Context, Transmit) error { <-revoke; return ErrReject },
		)
		out := make(chan event)
		s.start("", s.channel.Stream, out)
		synctest.Wait()
		close(revoke)
		synctest.Wait()
		select {
		case err := <-stopped:
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		default:
			t.Fatal("producer still waiting for writer")
		}
		if e := <-out; !errors.Is(e.err, ErrReject) || e.data != nil {
			t.Fatal(e)
		}
		if err := s.stop(""); !errors.Is(err, ErrReject) {
			t.Fatal(err)
		}
	})
}

func TestStreamTerminationPriority(t *testing.T) {
	stream := Streams(
		func(context.Context, Transmit) error { return ErrReject },
		func(ctx context.Context, _ Transmit) error { <-ctx.Done(); return ErrUnauthorized },
	)
	if err := stream(t.Context(), nil); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}

// Replay Switch.tla at the writer boundary. An unbuffered send releases
// the producer before the writer inspects the event.
func TestRetiredSourceEvents(t *testing.T) {
	t.Run("denial", func(t *testing.T) {
		s := &subscription{id: "chat", ctx: t.Context()}
		c := session{subs: map[string]*subscription{s.id: s}, events: make(chan event)}
		s.start("room", func(context.Context, Transmit) error { return ErrUnauthorized }, c.events)
		e := <-c.events
		<-e.source.Done()
		if err := c.deliver(e); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("lost denial after producer exit: %v", err)
		}
		if err := s.stop("room"); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("lost denial at join: %v", err)
		}
	})
	t.Run("payload", func(t *testing.T) {
		s := &subscription{id: "chat", ctx: t.Context()}
		c := session{subs: map[string]*subscription{s.id: s}, events: make(chan event)}
		old := make(chan context.Context)
		s.start("room", func(ctx context.Context, _ Transmit) error {
			old <- ctx
			<-ctx.Done()
			return ctx.Err()
		}, c.events)
		source := <-old
		next := func(ctx context.Context, _ Transmit) error { <-ctx.Done(); return ctx.Err() }
		if err := c.respond(s, StreamChange{Name: "room", Stream: next}); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := s.stop("room"); err != nil {
				t.Error(err)
			}
		}()
		// Force the select branch where a detached send finishes encoding
		// after replacement and wins the rendezvous despite cancellation.
		// A canceled writer makes any attempted write return an error.
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		c.ctx = ctx
		e := event{sub: s, source: source, data: []byte("1"), written: make(chan error, 1)}
		if err := c.deliver(e); err != nil || len(e.written) != 0 {
			t.Fatalf("retired payload reached writer: %v", err)
		}
	})
}

// All producers must see cancellation before the writer waits for any
// one of them. A sequential cancel-and-join deadlocks at this barrier.
func TestStopAllStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failures := []error{context.Canceled, ErrReject, errors.New("cleanup"), ErrUnauthorized, errCallbackPanic}
		for i, a := range failures {
			for j, b := range failures {
				s := &subscription{ctx: t.Context()}
				left, right := make(chan struct{}), make(chan struct{})
				producer := func(err error, own, peer chan struct{}) Stream {
					return func(ctx context.Context, _ Transmit) error {
						<-ctx.Done()
						close(own)
						<-peer
						return err
					}
				}
				s.start("", producer(a, left, right), nil)
				s.start("alerts", producer(b, right, left), nil)
				var want error
				if n := max(i, j); n > 0 {
					want = failures[n]
				}
				if got := s.stopAll(); !errtree.Exact(got, want) || len(s.sources) != 0 || s.ctx.Err() != nil {
					t.Fatalf("stop (%v, %v): got %v want %v, sources %d, ctx %v", a, b, got, want, len(s.sources), s.ctx.Err())
				}
			}
		}
	})
}
