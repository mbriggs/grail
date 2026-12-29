package job

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

type sqliteRetryCounts map[string]int

func (counts *sqliteRetryCounts) Scan(src any) error {
	if src == nil {
		*counts = nil
		return nil
	}
	text, ok := src.(string)
	if !ok {
		return errors.New("job: invalid retry counts")
	}
	return json.Unmarshal([]byte(text), counts)
}

func (r sqliteClaimRunner) decision(c sqliteLease, failure error) jobrun.Decision {
	d := jobrun.Decision{Cause: failure, Index: -1}
	if errtree.Exact(failure, jobrun.ErrHookSkipped) {
		return jobrun.Decision{Index: -1, Discard: true, Cause: jobrun.ErrAborted}
	}
	if errtree.Exact(failure, jobrun.ErrStartedLate) {
		d.Discard = c.BatchID == 0 // Its batch would count a deleted job as completed.
		return d
	}
	if errtree.Exact(failure, errSQLiteExpired) || errors.Is(failure, ErrOutcomeUnknown) {
		return d
	}
	if wait, ok := jobrun.Deferral(failure); ok {
		d.Retry, d.Deferred, d.Wait = true, true, wait
		return d
	}
	if r.Decide != nil {
		if result, ok := r.Decide(c.counts, failure); ok {
			return result
		}
	}
	if errors.Is(failure, jobrun.ErrInvalidStep) || errors.Is(failure, jobrun.ErrResumeLimit) {
		return d
	}
	if jobrun.DefaultAttempt(c.Attempt, c.counts) < r.Attempts && !errors.Is(failure, jobrun.ErrInvalidPayload) {
		d.Retry = true
		d.Wait = r.Wait
	}
	return d
}

// claimOutcome crosses the acknowledgement boundary only for observed attempts.
type sqliteClaimOutcome struct {
	Storage            error
	Batch              *sqliteBatchProgress
	Promotions         []sqlitePromotion
	Decision           jobrun.Decision
	Released, Finished bool
}

func (c sqliteLease) finish(ctx context.Context, d jobrun.Decision, storage error, released bool) error {
	assert.That(!released || !d.Retry && !d.Discard && d.Progress == nil, "job: released claim also resolved")
	if c.Outcome != nil {
		c.Outcome.Decision, c.Outcome.Storage = d, storage
		c.Outcome.Released, c.Outcome.Finished = released, true
	}
	// A committed continuation or wait carries its triggering error on its
	// event. Only failed storage should fail this poll.
	if (d.Discard || d.Deferred || d.Progress != nil) && storage == nil {
		return nil
	}
	parked := d.Cause != nil && !released && !d.Retry && !d.Discard && d.Progress == nil
	return jobrun.Finish(ctx, d.Cause, storage, parked, d.Report)
}

func (c sqliteLease) save(ctx context.Context, until time.Time, try func(context.Context) error) error {
	return jobrun.Save(ctx, limitsFor(ctx).saveUntil(until), func(saving context.Context) error {
		if c.Outcome != nil { // An earlier try may have rolled back.
			*c.Outcome = sqliteClaimOutcome{}
		}
		return try(saving)
	})
}

// resolve saves what a handler decided. unsaved describes a save that failed.
func (r sqliteClaimRunner) resolve(ctx context.Context, db *sql.DB, c sqliteLease, until time.Time, failure error, unsaved func(error) error) error {
	finish := context.WithoutCancel(ctx)
	if failure == nil {
		err := c.save(ctx, until, func(saving context.Context) error { return c.succeed(saving, db) })
		return c.finish(finish, jobrun.Decision{}, unsaved(err), false)
	}
	if jobrun.Interrupted(ctx, failure) {
		err := c.save(ctx, until, func(saving context.Context) error { return c.release(saving, db) })
		return c.finish(finish, jobrun.Decision{}, err, true)
	}
	decided := r.decision(c, failure)
	if decided.Report {
		report.Send(finish, decided.Cause, report.Options{Source: "application.active_job"})
	}
	var d jobrun.Decision
	err := c.save(ctx, until, func(saving context.Context) error {
		d = decided // A failed callback changes it, and its transaction may not commit.
		if !d.Retry && r.Stop != nil {
			return r.stop(saving, db, c, &d)
		}
		return c.applyDecision(saving, db, d)
	})
	return c.finish(finish, d, unsaved(err), false)
}

func (c sqliteLease) applyDecision(ctx context.Context, db sqliteWriter, d jobrun.Decision) error {
	if d.Discard {
		return c.complete(ctx, db)
	}
	if d.Name != "" || d.Progress != nil {
		// Another try to save counts from the same place.
		c.counts = maps.Clone(c.counts)
		if c.counts == nil {
			c.counts = sqliteRetryCounts{}
		}
		n, err := jobrun.NextAttempt(c.counts[d.Name])
		if err != nil {
			return err
		}
		c.counts[d.Name] = n
	}
	var counts any
	if len(c.counts) > 0 {
		data, err := json.Marshal(c.counts)
		if err != nil {
			return err
		}
		counts = string(data)
	}
	const update = "UPDATE grail_jobs_pending SET token=NULL,reserved_until=NULL,retry_counts=?,last_error=?"
	if !d.Retry && d.Progress == nil {
		return c.acknowledge(ctx, db, true, update+",continuation=coalesce(?,continuation),failures=failures+1,failed_at="+sqliteNow, counts, sqliteDiagnostic(d.Cause), c.kept)
	}
	delay := d.Wait.Milliseconds()
	if d.Wait%time.Millisecond != 0 {
		delay++
	}
	progress := d.Progress
	var last any
	if progress == nil {
		last = sqliteDiagnostic(d.Cause)
		progress = c.kept
	}
	uncounted := 0
	if d.Deferred {
		uncounted = 1
	}
	return c.acknowledge(ctx, db, false, update+`,attempts=attempts-?,continuation=coalesce(?,continuation),queue=coalesce(nullif(?,''),queue),priority=coalesce(?,priority),
 admission=CASE WHEN key_digest IS NULL THEN 'ready' ELSE 'scheduled' END,
 available_at=`+sqliteNow+"+?", counts, last, uncounted, progress, d.Queue, d.Priority, delay)
}

// Acquire the writer and verify ownership before calling application code.
// Only a clean savepoint rollback lets us park a failed callback.
func (r sqliteClaimRunner) stop(ctx context.Context, db *sql.DB, c sqliteLease, d *jobrun.Decision) error {
	return sqliteTransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := c.renew(ctx, tx); err != nil {
			return err
		}
		if err := c.watchCommit(tx, d); err != nil {
			return err
		}
		settled := false
		err := sqliteTransactionFunc(ctx, tx, func(work *sqlite.Tx) (err error) {
			defer func() {
				if v := recover(); v != nil {
					assert.Rethrow(v)
					err = &sqliteWorkFailure{fmt.Errorf("job stop callback panic: %w", &report.Panic{Value: v, Stack: debug.Stack()})}
				}
			}()
			if settled, err = r.Stop(inTransaction(ctx), work, c, *d); err != nil {
				return &sqliteWorkFailure{err}
			}
			return nil
		})
		if failed, ok := sqliteDirectFailure(err); ok {
			d.Discard = false
			d.Cause = errors.Join(d.Cause, failed.error)
		} else if err != nil {
			return err
		}
		if err = c.applyDecision(ctx, tx, *d); err != nil || !settled {
			return err
		}
		// Failing it first counts it in its batch. After a crash only the open mark shows
		// that a call may have been made.
		_, err = tx.ExecContext(ctx, `DELETE FROM grail_jobs_pending WHERE id=? AND failed_at IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM grail_jobs_effects e WHERE e.job_id=grail_jobs_pending.id AND e.finished_at IS NULL)`, c.ID)
		return err
	})
}
