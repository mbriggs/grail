// Package jobrun shares worker timing and cancellation across native queues.
package jobrun

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

const Lease = time.Minute

var (
	ErrClaimLost    = errors.New("job: claim lost")
	ErrGraceExpired = errors.New("job: worker grace expired")
)

func Interrupted(ctx context.Context, err error) bool {
	return errtree.Exact(context.Cause(ctx), ErrGraceExpired) && errtree.Only(err, context.Canceled)
}

// Guard renews the lease until the handler returns. Cancellation asks the
// handler to unwind, even if the worker's grace period has elapsed. It returns the end of
// the last lease that the database confirmed.
func Guard(ctx context.Context, polled time.Time, renew func(context.Context) error, run func(context.Context)) (time.Time, error) {
	until := polled.Add(Lease)
	if !time.Now().Before(until) {
		return until, ErrClaimLost
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	beats, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	done := make(chan error, 1)
	go func() {
		err := Heartbeat(beats, polled, cancel, func(tick context.Context) error {
			started := time.Now()
			err := renew(tick)
			if err == nil {
				until = started.Add(Lease)
			}
			return err
		})
		cancel()
		done <- err
	}()
	run(work)
	stop()
	err := <-done
	return until, err
}

func Heartbeat(ctx context.Context, polled time.Time, cancelWork context.CancelFunc, renew func(context.Context) error) error {
	// Request start is a conservative lower bound on the database grant.
	start := polled
	deadline := start.Add(Lease)
	next := start.Add(Lease / 3)
	var last error
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Until(next)):
		}
		started := time.Now()
		if !started.Before(deadline) {
			return errors.Join(ErrClaimLost, last)
		}
		tick, cancel := context.WithDeadline(ctx, minTime(deadline, started.Add(Lease/3)))
		// A driver can outlive the tick deadline. Cancel work independently
		// but wait for the in-flight call before returning the connection.
		expiry := time.AfterFunc(time.Until(deadline), cancelWork)
		err := renew(tick)
		cancel()
		if !expiry.Stop() || !time.Now().Before(deadline) {
			return errors.Join(ErrClaimLost, err)
		}
		if errors.Is(err, ErrClaimLost) {
			return err
		}
		// Handler completion stops the in-flight renewal. A confirmed loss
		// above takes precedence over an ordinary stop.
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		if err != nil {
			last = err
			next = minTime(deadline, time.Now().Add(time.Second))
			continue
		}
		last = nil
		deadline = started.Add(Lease)
		next = started.Add(Lease / 3)
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// SQLiteNow samples the database clock in milliseconds during the write.
const SQLiteNow = "CAST(unixepoch('subsec') * 1000 AS INTEGER)"
