package jobrun

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"
)

type stateError string

func (e stateError) Error() string    { return "state " + string(e) }
func (e stateError) SQLState() string { return string(e) }

func TestSave(t *testing.T) {
	broken := io.ErrUnexpectedEOF
	for _, tt := range []struct {
		name  string
		fails []error
		tries int
		want  error
	}{
		{"at once", nil, 1, nil},
		{"after lost connections", []error{broken, broken, broken}, 4, nil},
		{"after a restart", []error{stateError("57P01"), stateError("57P03")}, 3, nil},
		{"after a conflict", []error{stateError("40001"), stateError("55P03")}, 3, nil},
		{"after a failover", []error{stateError("25006")}, 2, nil},
		{"lost claim", []error{ErrClaimLost}, 1, ErrClaimLost},
		{"claim gone after a lost reply", []error{broken, ErrClaimLost}, 2, ErrClaimLost},
		{"refused", []error{stateError("23514")}, 1, stateError("23514")},
		{"refused later", []error{broken, stateError("23514")}, 2, stateError("23514")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tries := 0
				err := Save(t.Context(), time.Now().Add(Lease), func(context.Context) error {
					tries++
					if tries <= len(tt.fails) {
						return tt.fails[tries-1]
					}
					return nil
				})
				if tries != tt.tries || !errors.Is(err, tt.want) {
					t.Fatalf("%d tries, %v", tries, err)
				}
			})
		})
	}
}

// Every way to give up has a limit, even if no try ever returns by itself.
func TestSaveLimits(t *testing.T) {
	silent := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	for _, tt := range []struct {
		name        string
		claim, stop time.Duration
		want        time.Duration
	}{
		{"claim runs out", 40 * time.Second, time.Hour, 40 * time.Second},
		{"worker stops", 40 * time.Second, 12 * time.Second, 17 * time.Second},
		{"worker has stopped", 40 * time.Second, 0, 5 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tt.stop == 0 {
					cancel()
				} else {
					defer time.AfterFunc(tt.stop, cancel).Stop()
				}
				start := time.Now()
				err := Save(ctx, start.Add(tt.claim), silent)
				if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) || time.Since(start) != tt.want {
					t.Fatalf("gave up after %v: %v", time.Since(start), err)
				}
			})
		})
	}
}
