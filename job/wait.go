package job

import (
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// WaitUntil returns an error that puts the job back until t, for work that can't go on yet:
// a service said when to come back, or something isn't ready. Cause says why, and may be nil.
//
// Waiting isn't a failure. It uses up no attempt, asks no Rule and reports nothing. The job
// gives back its place under a concurrency limit and stays in its batch. It keeps the steps
// it has finished and then starts again from the top, so return this before a call that must
// not be repeated.
//
// There is no limit to how often a job may wait. Options.StartWithin ends it, but not once a
// step is finished, so such a job needs a deadline of its own. A time less than a second away
// counts as one second. In HandleTx the transaction rolls back.
//
// If cause holds ErrOutcomeUnknown, the job fails instead.
func WaitUntil(t time.Time, cause error) error {
	return &jobrun.Deferred{Until: t, Cause: cause}
}
