package job

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

// Located is a job that is still in the database. It leaves out the payload, which can hold
// private data, but LastError is the application's own text.
type Located struct {
	JobID    int64
	Queue    string
	State    State
	Attempts int
	Priority int32
	// LastError is empty until an attempt fails.
	LastError  string    `json:",omitzero"`
	EnqueuedAt time.Time `json:",omitzero"`
	// DueAt is when a job that waits could start, or could have.
	DueAt time.Time `json:",omitzero"`
	// StartedAt is when a worker took a job that is claimed or expired. Renewing the claim
	// keeps it, and the next attempt gets its own. It is zero if the worker took the job
	// before the migration that records it.
	StartedAt time.Time `json:",omitzero"`
	// Failure is set for a parked job. Pass its ID to Retry or Discard on the queue.
	Failure *Failure `json:",omitzero"`
}

// Filter picks jobs. A field that is empty picks any.
type Filter struct {
	Queue string
	State State
	// StartedBefore picks the jobs that a worker took before then, to find those that hang.
	// It leaves out a job without a StartedAt.
	StartedBefore time.Time
}

// Find looks jobs up by ID, in ID order, for people and agents that know only the ID.
// It leaves out those that finished, were discarded or never existed.
func Find(ctx context.Context, db record.DB, ids ...int64) ([]Located, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	sqlite, err := inspected(db)
	if err != nil {
		return nil, err
	}
	if sqlite {
		list, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		return located(ctx, db, true, " WHERE id IN (SELECT value FROM json_each(?1)) ORDER BY id", string(list))
	}
	return located(ctx, db, false, " WHERE id=ANY($1) ORDER BY id", ids)
}

// List returns a page of jobs, for a staff page. With StateFailed the latest failure comes
// first, and otherwise the job with the highest ID. Start with a zero Located, then pass the
// last one of the page. Each page shows the jobs as they are by then, so a job that fails
// again in between moves to the top. A page that finds few jobs may still read the whole queue.
func List(ctx context.Context, db record.DB, filter Filter, after Located, size int) ([]Located, error) {
	if size <= 0 {
		return nil, errors.New("job: expected a positive page size")
	}
	sqlite, err := inspected(db)
	if err != nil {
		return nil, err
	}
	where, args, err := filter.where(sqlite)
	if err != nil {
		return nil, err
	}
	arg := func(value any) string {
		args = append(args, value)
		return placeholder(sqlite, len(args))
	}
	order := " ORDER BY id DESC"
	if filter.State == StateFailed {
		order = " ORDER BY failed_at DESC,id DESC"
	}
	switch {
	case after.JobID < 0:
		return nil, errors.New("job: invalid cursor")
	case after.JobID == 0:
	case filter.State != StateFailed:
		where += " AND id<" + arg(after.JobID)
	case after.Failure == nil || after.Failure.FailedAt.IsZero():
		return nil, errors.New("job: expected the last failed job of a page")
	default:
		var at any = after.Failure.FailedAt
		if sqlite {
			at = after.Failure.FailedAt.UnixMilli()
		}
		where += " AND (failed_at,id)<(" + arg(at) + "," + arg(after.JobID) + ")"
	}
	where += order + " LIMIT " + arg(size)
	return located(ctx, db, sqlite, where, args...)
}

func (f Filter) where(sqlite bool) (where string, args []any, err error) {
	where = " WHERE true"
	if f.Queue != "" {
		args = append(args, f.Queue)
		where += " AND queue=" + placeholder(sqlite, len(args))
	}
	if f.State != "" {
		rule, ok := jobrun.StateRule(sqlite, f.State)
		if !ok {
			return "", nil, fmt.Errorf("job: unknown state %q", f.State)
		}
		where += " AND " + rule
	}
	if f.StartedBefore.IsZero() {
		return where, args, nil
	}
	// started_at stays after the attempt, so ask for a claim too.
	if sqlite { // It keeps milliseconds.
		args = append(args, f.StartedBefore.Add(time.Millisecond-1).UnixMilli())
		where += " AND token IS NOT NULL AND failed_at IS NULL AND started_at<"
	} else {
		args = append(args, scheduledAt(f.StartedBefore))
		where += " AND claim_token IS NOT NULL AND failed_at IS NULL AND started_at<"
	}
	return where + placeholder(sqlite, len(args)), args, nil
}

func placeholder(sqlite bool, n int) string {
	if sqlite {
		return "?" + strconv.Itoa(n)
	}
	return "$" + strconv.Itoa(n)
}

func inspected(db record.DB) (sqlite bool, err error) {
	if isSQLite(db) {
		return true, checkSQLite(db)
	}
	return false, checkPostgres(db)
}

func located(ctx context.Context, db record.DB, sqlite bool, rest string, args ...any) ([]Located, error) {
	if sqlite {
		return record.Collect(ctx, db, `SELECT id,queue,`+jobrun.StateColumn(true)+`,failures,attempts,priority,failed_at,coalesce(last_error,''),
 enqueued_at,scheduled_at,available_at,started_at FROM grail_jobs_pending`+rest, args, func(row record.Scanner) (Located, error) {
			var generation int64
			var failed, submitted, scheduled, available, started sql.NullInt64
			var l Located
			err := row.Scan(&l.JobID, &l.Queue, &l.State, &generation, &l.Attempts, &l.Priority, &failed, &l.LastError,
				&submitted, &scheduled, &available, &started)
			at := func(ms sql.NullInt64) sql.NullTime {
				return sql.NullTime{Time: time.UnixMilli(ms.Int64).UTC(), Valid: ms.Valid}
			}
			l.complete(FailureID{JobID: l.JobID, Generation: generation}, at(failed), at(submitted), at(scheduled), at(available), at(started))
			return l, err
		})
	}
	return record.Collect(ctx, db, `SELECT id,queue,`+jobrun.StateColumn(false)+`,coalesce(failure_id,0),attempts,priority,failed_at,coalesce(last_error,''),
 CASE WHEN isfinite(enqueued_at) THEN enqueued_at END,CASE WHEN isfinite(scheduled_at) THEN scheduled_at END,
 CASE WHEN isfinite(available_at) THEN available_at END,started_at FROM grail_jobs.pending`+rest, args, func(row record.Scanner) (Located, error) {
		var failure int64
		var failed, submitted, scheduled, available, started sql.NullTime
		var l Located
		err := row.Scan(&l.JobID, &l.Queue, &l.State, &failure, &l.Attempts, &l.Priority, &failed, &l.LastError,
			&submitted, &scheduled, &available, &started)
		l.complete(FailureID{ID: failure}, failed, submitted, scheduled, available, started)
		return l, err
	})
}

// complete sets the times that mean something in the job's state.
func (l *Located) complete(id FailureID, failed, submitted, scheduled, available, started sql.NullTime) {
	utc := func(t sql.NullTime) time.Time {
		if !t.Valid {
			return time.Time{}
		}
		return t.Time.UTC()
	}
	l.EnqueuedAt = utc(submitted)
	switch l.State {
	case StateFailed:
		l.Failure = &Failure{ID: id, JobID: l.JobID, Attempts: l.Attempts, Priority: l.Priority, FailedAt: utc(failed),
			LastError: l.LastError, EnqueuedAt: l.EnqueuedAt, ScheduledAt: utc(scheduled)}
	case StateClaimed, StateExpired: // Here available_at is when the claim ends.
		l.StartedAt = utc(started)
	case StateReady, StateScheduled, StateBlocked:
		l.DueAt = utc(available)
	}
}
