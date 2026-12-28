package jobrun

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
	Key        string
	Group      string
	Duration   time.Duration
	Limit      int32
	OnConflict Conflict
}

// Conflict says what happens to a new job whose key is taken. SQLite stores the number.
type Conflict uint8

const (
	Keep Conflict = iota
	Discard
	DiscardIfWaiting
)

func (c Concurrency) Normalize() (Concurrency, error) {
	if c == (Concurrency{}) {
		return c, nil
	}
	if c.Key == "" || c.Limit < 0 || c.Limit == math.MaxInt32 || c.Duration < 0 || c.Duration > 0 && c.Duration < time.Microsecond {
		return c, errors.New("job: invalid concurrency key, limit or duration")
	}
	if c.OnConflict > DiscardIfWaiting {
		return c, errors.New("job: unknown Concurrency.OnConflict")
	}
	if c.Limit == 0 {
		c.Limit = 1
	}
	if c.Duration == 0 {
		c.Duration = 3 * time.Minute
	}
	return c, nil
}

// CheckWaiting refuses DiscardIfWaiting where a waiting job couldn't stand for the new one.
// plain is false for a job with a batch, a time or a start limit.
func (c Concurrency) CheckWaiting(queue string, plain bool) error {
	if c.OnConflict != DiscardIfWaiting || plain && c.Limit <= 1 && (c.Group == "" || c.Group == queue) {
		return nil
	}
	return errors.New("job: DiscardIfWaiting doesn't work with a Limit above one, a Group, At, StartWithin or a batch")
}

func (c Concurrency) Digest(queue string) []byte {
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
