package job

import (
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// Concurrency reserves capacity as a job becomes ready. The zero value
// disables limits. Group defaults to the enqueue queue, Limit to one,
// and Duration to three minutes for a job waiting to start.
type Concurrency struct {
	Key      string
	Group    string
	Duration time.Duration
	Limit    int32
	// OnConflict decides about a new job whose key is taken. Jobs with one key can differ.
	OnConflict Conflict
}

// Conflict says what happens to a new job whose key is taken. A dropped job is no
// error. A job that has started once is never dropped because of its key.
type Conflict = jobrun.Conflict

const (
	// Keep queues the job behind the others. It is the default.
	Keep = jobrun.Keep
	// Discard drops the job when it is due and there is no free place. A change made
	// while the other job runs can be missed.
	Discard = jobrun.Discard
	// DiscardIfWaiting drops the job if another one with the key waits to start in the
	// same queue. Make the change in the same transaction and let the handler read it:
	// then a job that starts after the commit sees it. The waiting job can't start before
	// that commit, and it keeps its own payload.
	// It works only with a Limit of one, and without a Group, At, StartWithin or batch.
	DiscardIfWaiting = jobrun.DiscardIfWaiting
)

// checkWaiting refuses options that DiscardIfWaiting can't keep its promise with.
func (o Options) checkWaiting(queue string) error {
	return jobrun.Concurrency(o.Concurrency).CheckWaiting(queue, o.Batch == 0 && o.At.IsZero() && o.StartWithin == 0)
}

// checkCallback refuses DiscardIfWaiting: a waiting callback reports on another batch.
func (c Concurrency) checkCallback() error {
	if c.OnConflict == DiscardIfWaiting {
		return errors.New("job: a batch callback can't use DiscardIfWaiting")
	}
	return nil
}

func (c Concurrency) normalized() (Concurrency, error) {
	n, err := jobrun.Concurrency(c).Normalize()
	return Concurrency(n), err
}

func (c Concurrency) digest(queue string) []byte {
	return jobrun.Concurrency(c).Digest(queue)
}
