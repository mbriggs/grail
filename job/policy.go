package job

import (
	"errors"
	"math"
	"math/rand/v2"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// Unlimited allows a matching rule to retry until the handler succeeds.
const Unlimited = jobrun.Unlimited

// Delay receives the number of failures for this rule, starting at one.
type Delay func(failures int, cause error) time.Duration

// Fixed adds a random fraction of d in [0, jitter) to each delay.
func Fixed(d time.Duration, jitter float64) Delay {
	return func(int, error) time.Duration { return jittered(d, jitter, 0) }
}

// Polynomial follows Active Job's polynomially_longer algorithm. Jitter
// applies to the fourth power term, before the two-second offset.
// Nonpositive failure counts return an invalid (negative) delay.
func Polynomial(jitter float64) Delay {
	return func(n int, _ error) time.Duration {
		if n < 1 {
			return -1
		}
		// 310^4 seconds exceeds time.Duration. Saturate instead of wrapping.
		if n >= 310 {
			return jittered(math.MaxInt64, jitter, 2*time.Second)
		}
		x := int64(n)
		return jittered(time.Duration(x*x*x*x)*time.Second, jitter, 2*time.Second)
	}
}

func jittered(base time.Duration, jitter float64, offset time.Duration) time.Duration {
	if base < 0 || jitter < 0 || math.IsNaN(jitter) || math.IsInf(jitter, 0) {
		return -1
	}
	if base >= math.MaxInt64-offset {
		return math.MaxInt64
	}
	if jitter == 0 {
		return base + offset
	}
	// #nosec G404 -- Retry jitter spreads work across time and carries no secret.
	extra := rand.Float64() * float64(base) * jitter
	if extra >= float64(math.MaxInt64-base-offset) {
		return math.MaxInt64
	}
	return base + offset + time.Duration(extra)
}

// Stop describes a terminal decision before it is committed.
type Stop struct {
	Cause     error
	Rule      string
	JobID     int64
	Attempts  int
	Discarded bool
	settled   *bool
}

// Settle removes a job that would stay among the failures, once OnStop has returned nil. The
// failure still counts in its batch and is still reported, but nobody can retry the job. It
// stays if OnStop returns an error, or if a call it made with Once has an unknown outcome,
// because somebody has to find out what happened. A discarded job is removed anyway.
// Call Settle before OnStop returns, and not from another goroutine.
func (s Stop) Settle() {
	if s.settled != nil {
		*s.settled = true
	}
}

// settles reports a failed job that its callback has dealt with.
func (s Stop) settles() bool {
	return *s.settled && !s.Discarded && !errors.Is(s.Cause, ErrOutcomeUnknown)
}
