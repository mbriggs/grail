package job

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Advance only the worker's clock. SQLite can still accept a renewal
// that the handler has no way to distinguish from a failed one.
func TestDelayedRenewalReply(t *testing.T) {
	for _, mode := range []string{"success", "busy"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				delayedRenewal(t, mode)
			})
		})
	}
}

func delayedRenewal(t *testing.T, mode string) {
	ctx := t.Context()
	db, other := openQueue(t)
	if err := enqueue(ctx, db, "q", []byte("tea")); err != nil {
		t.Fatal(err)
	}
	c, err := takeLease(ctx, db, "q")
	if err != nil {
		t.Fatal(err)
	}
	if mode == "busy" {
		lock, beginTxErr := other.BeginTx(ctx, nil)
		if beginTxErr != nil {
			t.Fatal(beginTxErr)
		}
		defer testcases.Rollback(t, lock)
	}
	// Confirm one renewal on the uncontended connection. The delayed
	// second reply must respect the extended window.
	wantCalls, window := 1, jobrun.Lease
	if mode == "success" {
		wantCalls++
		window += jobrun.Lease / 3
	}
	start := time.Now()
	reply := make(chan struct{})
	calls := 0
	_, err = jobrun.Guard(ctx, start, func(tick context.Context) error {
		calls++
		renewErr := c.renew(tick, db)
		if mode == "busy" {
			if busy, ok := errors.AsType[*sqlite.Error](renewErr); !ok || busy.Code() != sqlite3.SQLITE_BUSY {
				t.Error("expected writer contention", renewErr)
			}
		} else if renewErr != nil {
			t.Error(renewErr)
		}
		if calls == wantCalls {
			<-reply
		}
		return renewErr
	}, func(work context.Context) {
		defer close(reply)
		select {
		case <-work.Done():
			if elapsed := time.Since(start); elapsed != window {
				t.Error("canceled after", elapsed)
			}
		case <-time.After(window + time.Second):
			t.Error("handler still running after the last confirmed lease")
		}
	})
	if calls != wantCalls || !errors.Is(err, ErrClaimLost) {
		t.Fatal(calls, err)
	}
}
