// Package jobrun shares worker timing and cancellation across native queues.
package jobrun

import (
	"context"
	"errors"
	"time"
)

const Lease = time.Minute

var (
	ErrClaimLost    = errors.New("job: claim lost")
	ErrGraceExpired = errors.New("job: worker grace expired")
)

func Interrupted(ctx context.Context, err error) bool {
	return context.Cause(ctx) == ErrGraceExpired && SingleCause(err, func(e error) bool { return e == context.Canceled })
}

// A singleton Join is a wrapper. At a fork we cannot classify the
// entire error by one branch. Bound malformed or cyclic unwrap chains.
func SingleCause(err error, match func(error) bool) bool {
	for depth := 0; depth < 64 && err != nil; depth++ {
		if match(err) {
			return true
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			children := joined.Unwrap()
			if len(children) != 1 {
				return false
			}
			err = children[0]
		} else {
			err = errors.Unwrap(err)
		}
	}
	return false
}

// Cancellation asks the handler to unwind. Keep renewing until it actually
// returns, even if the worker's grace period has already elapsed.
func Guard(ctx context.Context, polled time.Time, renew func(context.Context) error, run func(context.Context)) error {
	if time.Since(polled) >= Lease {
		return ErrClaimLost
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	beats, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	done := make(chan error, 1)
	go func() {
		err := Heartbeat(beats, polled, cancel, renew)
		cancel()
		done <- err
	}()
	run(work)
	stop()
	return <-done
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
		if ctx.Err() != nil {
			return nil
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
