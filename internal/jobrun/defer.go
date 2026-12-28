package jobrun

import (
	"errors"
	"fmt"
	"time"
)

// minDefer keeps a job whose time has already come from running in a tight loop, since
// waiting uses up no attempt.
const minDefer = time.Second

// Deferred is an error that puts its job back without counting the attempt.
type Deferred struct {
	Until time.Time
	Cause error
}

func (e *Deferred) Error() string {
	if e.Cause == nil {
		return "job: waiting until " + e.Until.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("job: waiting until %s: %v", e.Until.UTC().Format(time.RFC3339), e.Cause)
}

func (e *Deferred) Unwrap() error { return e.Cause }

// Deferral reports how long a job wants to wait. Check for ErrOutcomeUnknown first.
func Deferral(err error) (time.Duration, bool) {
	d, ok := errors.AsType[*Deferred](err)
	if !ok {
		return 0, false
	}
	return max(minDefer, time.Until(d.Until)), true
}
