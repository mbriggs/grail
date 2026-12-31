package job

import (
	"errors"
	"math"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// Unlimited allows a matching rule to retry until the handler succeeds.
const Unlimited = jobrun.Unlimited

// Delay receives the number of failures for this rule, starting at one.
type Delay func(failures int, cause error) time.Duration

// Fixed adds a random fraction of d in [0, jitter) to each delay.
func Fixed(d time.Duration, jitter float64) Delay {
	return func(int, error) time.Duration { return jobrun.Jittered(d, jitter, 0) }
}

// Polynomial follows Active Job's polynomially_longer algorithm. Jitter
// applies to the fourth power term, before the two-second offset.
// Nonpositive failure counts return an invalid (negative) delay.
func Polynomial(jitter float64) Delay {
	return func(n int, _ error) time.Duration { return jobrun.Polynomial(n, jitter, math.MaxInt64) }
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
