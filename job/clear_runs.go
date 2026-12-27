package job

import (
	"context"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

const (
	defaultKeepRuns   = 30 * 24 * time.Hour
	clearRunsInterval = time.Hour
)

// runClearer deletes old records of scheduled runs between a scheduler's ticks. It looks
// at one page per tick until it reaches the cutoff, then starts over an hour later.
type runClearer struct {
	keep   time.Duration
	size   int
	next   time.Time
	cutoff time.Time // Zero between sweeps.
	mark   jobrun.RunMark
}

func (s Scheduler) runClearer() *runClearer {
	keep := s.KeepRuns
	if keep == 0 {
		keep = defaultKeepRuns
	}
	return &runClearer{keep: keep, size: s.pageSize()}
}

func (c *runClearer) tick(ctx context.Context, db record.DB, now time.Time) error {
	if c.keep < 0 || now.Before(c.next) {
		return nil
	}
	if c.cutoff.IsZero() {
		c.cutoff, c.mark = now.Add(-c.keep), jobrun.RunMark{}
	}
	clearRuns := jobrun.ClearRuns
	if isSQLite(db) {
		clearRuns = jobrun.SQLiteClearRuns
	}
	mark, more, err := clearRuns(ctx, db, c.mark, c.cutoff, c.size)
	c.mark = mark
	if err != nil || !more {
		c.cutoff, c.next = time.Time{}, now.Add(clearRunsInterval)
	}
	return err
}
