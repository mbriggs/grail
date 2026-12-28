package jobrun

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestHeartbeatStop(t *testing.T) {
	for _, lost := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			started := make(chan struct{})
			start := time.Now()
			_, err := Guard(t.Context(), start, func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				if lost {
					return errors.Join(ErrClaimLost, ctx.Err())
				}
				return ctx.Err()
			}, func(context.Context) { <-started })
			if lost {
				if !errors.Is(err, ErrClaimLost) || !errors.Is(err, context.Canceled) {
					t.Fatalf("stop hid a lost claim: %v", err)
				}
			} else if err != nil {
				t.Fatalf("clean stop reported %v", err)
			}
			if elapsed := time.Since(start); elapsed != Lease/3 {
				t.Fatalf("stop took %v, want only the first heartbeat interval", elapsed)
			}
		})
	}
}
