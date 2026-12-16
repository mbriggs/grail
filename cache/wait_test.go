package cache

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// Drive the polling loop without depending on a database timer.
type contestedStore struct {
	refreshStore
	polls  int
	cancel context.CancelFunc
}

func (s *contestedStore) binding() (string, version) { return "", version{} }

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

// Another worker always wins between inspection and claim. Neither
// operation blocks, so a lost claim must itself participate in backoff.
type racingStore struct {
	refreshStore
	attempts []time.Duration
	start    time.Time
}

func (s *racingStore) inspect(context.Context, string, FetchOptions) (refreshState, error) {
	return refreshState{}, nil
}

func (s *racingStore) claim(context.Context, string, string, FetchOptions, []byte) (bool, error) {
	s.attempts = append(s.attempts, time.Since(s.start))
	if len(s.attempts) > 10 {
		return false, errors.New("unbounded retries")
	}
	return false, nil
}

func TestLostLeaseBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 360*time.Millisecond)
		defer cancel()
		s := &racingStore{start: time.Now()}
		_, won, err := waitForLease(ctx, Fetch, s, "key", "token", FetchOptions{}, nil, nil)
		var want []time.Duration
		for _, ms := range []int{0, 5, 15, 35, 75, 155, 255, 355} {
			want = append(want, time.Duration(ms)*time.Millisecond)
		}
		if won || !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(s.attempts, want) {
			t.Fatal(s.attempts, won, err)
		}
	})
}

type failedRelease struct {
	refreshStore
	failure error
}

func (s failedRelease) release(ctx context.Context, _, _ string) error {
	if _, bounded := ctx.Deadline(); !bounded || ctx.Err() != nil {
		return errors.New("cleanup requires a fresh bounded context")
	}
	return s.failure
}

func TestLeaseCleanupFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	renewal, cleanup := errors.New("renewal"), errors.New("cleanup")
	err := releaseLease(ctx, failedRelease{failure: cleanup}, "key", "token", renewal)
	if !errors.Is(err, renewal) || !errors.Is(err, cleanup) {
		t.Fatal(err)
	}
}
