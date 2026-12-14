package job

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"time"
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
	if c == (Concurrency{}) {
		return c, nil
	}
	if c.Key == "" || c.Limit < 0 || c.Limit == math.MaxInt32 || c.Duration < 0 || c.Duration > 0 && c.Duration < time.Microsecond {
		return c, errors.New("job: invalid concurrency key, limit or duration")
	}
	if c.Limit == 0 {
		c.Limit = 1
	}
	if c.Duration == 0 {
		c.Duration = 3 * time.Minute
	}
	return c, nil
}

func (c Concurrency) columns(queue string) ([]any, error) {
	c, err := c.normalized()
	if err != nil || c.Key == "" {
		return nil, err
	}
	return []any{c.digest(queue), c.Limit, waitInterval(c.Duration), c.DiscardOnConflict}, nil
}

func (c Concurrency) digest(queue string) []byte {
	if c.Group == "" {
		c.Group = queue
	}
	// Length-prefix the group to keep arbitrary keys and group names distinct.
	h := sha256.New()
	h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(c.Group))))
	h.Write([]byte(c.Group))
	h.Write([]byte(c.Key))
	return h.Sum(nil)
}
