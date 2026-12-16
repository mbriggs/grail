package actioncable

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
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
