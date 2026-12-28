package jobrun

import (
	"errors"
	"fmt"
	"time"
)

// ErrExpired is the cause of a job that a worker took after its time to start.
var ErrExpired = errors.New("job: too late to start")

// ErrStartedLate is the claim's own error. A handler that returns ErrExpired is an ordinary
// failure, so the two must differ.
var ErrStartedLate = fmt.Errorf("%w, so it didn't run", ErrExpired)

// ErrLateAndUnclear keeps a late job whose earlier attempt made a call that nobody knows the
// outcome of. Dropping it would hide that.
var ErrLateAndUnclear = fmt.Errorf("%w: an earlier call never reported back (%w)", ErrOutcomeUnknown, ErrExpired)

// ValidStartWithin rejects a limit that no job could meet.
func ValidStartWithin(d time.Duration) error {
	if d < 0 {
		return errors.New("job: StartWithin can't be negative")
	}
	return nil
}
