package job

import (
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// Concurrency reserves capacity as a job becomes ready. The zero value
// disables limits. Group defaults to the enqueue queue, Limit to one,
// and Duration to three minutes for a job waiting to start.
type Concurrency struct {
	Key               string
	Group             string
	Limit             int32
	Duration          time.Duration
	DiscardOnConflict bool
}

func (c Concurrency) normalized() (Concurrency, error) {
	n, err := jobrun.Concurrency(c).Normalize()
	return Concurrency(n), err
}

func (c Concurrency) digest(queue string) []byte {
	return jobrun.Concurrency(c).Digest(queue)
}
