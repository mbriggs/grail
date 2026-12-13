package cache

import (
	"context"
	"errors"
	"testing"
)

// Drive the polling loop without depending on a database timer.
type contestedStore struct {
	refreshStore
	polls  int
	cancel context.CancelFunc
}

func (s *contestedStore) claim(context.Context, string, string, FetchOptions, []byte) (bool, error) {
	return s.polls == 2, nil
}

func (s *contestedStore) inspect(context.Context, string, FetchOptions) (refreshState, error) {
	s.polls++
	if s.cancel != nil {
		s.cancel()
	}
	return refreshState{Refreshing: s.polls == 1}, nil
}

func (s *contestedStore) release(context.Context, string, string) error { return nil }

func TestLeaseWaitOutcomes(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cancel", "takeover"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			store := new(contestedStore)
			if name == "cancel" {
				store.cancel = cancel
			}
			var events []Event
			ctx = WithObserver(ctx, func(_ context.Context, e Event) { events = append(events, e) })
			loadErr := errors.New("loader failed")
			_, err := fetch(ctx, store, "secret", FetchOptions{Force: true}, func(context.Context) ([]byte, error) { return nil, loadErr })
			if len(events) == 0 || events[0].Kind != LeaseWait || events[0].Hits != 0 || events[0].Stale {
				t.Fatal(events)
			}
			if name == "cancel" {
				if !errors.Is(err, context.Canceled) || len(events) != 1 || !events[0].Failed || events[0].Polls != 1 {
					t.Fatal(events, err)
				}
			} else if !errors.Is(err, loadErr) || len(events) != 2 || events[0].Failed || events[0].Polls != 2 || events[1].Kind != Generate || !events[1].Failed {
				t.Fatal(events, err)
			}
		})
	}
}
