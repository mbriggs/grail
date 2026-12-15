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

func (c Concurrency) columns(queue string) ([]any, error) {
	c, err := c.normalized()
	if err != nil || c.Key == "" {
		return nil, err
	}
	return []any{c.digest(queue), c.Limit, waitInterval(c.Duration), c.DiscardOnConflict}, nil
}
