package job

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"grail/calendar"
	"grail/record"
)

// Admin names a queue without requiring its payload type. Administrative
// operations never decode a job, so malformed jobs are manageable too.
type Admin string

func (q Queue[T]) Admin() Admin { return Admin(q) }

// Queues includes paused queues with no pending jobs.
func Queues(ctx context.Context, db record.DB) ([]Admin, error) {
	rows, err := db.Query(ctx, `SELECT queue FROM grail_jobs.pending UNION SELECT queue FROM grail_jobs.pauses ORDER BY queue`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[Admin])
}

// Pause stops claims whose statement starts after the pause commits.
// It does not cancel existing work, block acknowledgements or prevent enqueue.
func (q Admin) Pause(ctx context.Context, db record.Execer) error {
	_, err := db.Exec(ctx, "INSERT INTO grail_jobs.pauses(queue) VALUES($1) ON CONFLICT DO NOTHING", string(q))
	return err
}

func (q Admin) Resume(ctx context.Context, db record.Execer) error {
	_, err := db.Exec(ctx, "DELETE FROM grail_jobs.pauses WHERE queue=$1", string(q))
	return err
}

// Stats classifies every pending job once. Expired leases are reclaimable
// but remain separate from unclaimed ready jobs until a worker takes them.
type Stats struct {
	Paused                                              bool
	Ready, Scheduled, Blocked, Claimed, Expired, Failed int64
	Latency                                             time.Duration
}

// HumanLatency describes the age of the oldest ready job in whole seconds.
func (s Stats) HumanLatency() string {
	label := calendar.Decompose(s.Latency.Truncate(time.Second)).String()
	if s.Latency == math.MaxInt64 {
		return "at least " + label
	}
	return label
}

// Stats returns one statement snapshot. Latency measures the age of the
// oldest ready job since it became eligible, including time spent paused.
// Ages beyond time.Duration, including -infinity, saturate at its maximum.
func (q Admin) Stats(ctx context.Context, db queryRow) (Stats, error) {
	var s Stats
	var now time.Time
	var oldest pgtype.Timestamptz
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM grail_jobs.pauses WHERE queue=$1),
 count(*) FILTER (WHERE waiting AND due),
 count(*) FILTER (WHERE waiting AND NOT due),
 count(*) FILTER (WHERE blocked),
 count(*) FILTER (WHERE claimed AND NOT due),
 count(*) FILTER (WHERE claimed AND due),
 count(*) FILTER (WHERE failed),
 statement_timestamp(), min(available_at) FILTER (WHERE waiting AND due)
 FROM (SELECT failed_at IS NULL AND claim_token IS NULL AND NOT blocked AS waiting, blocked,
 claim_token IS NOT NULL AS claimed, failed_at IS NOT NULL AS failed,
 available_at, available_at<=statement_timestamp() AND (concurrency_key IS NULL OR slot IS NOT NULL) AS due
 FROM grail_jobs.pending WHERE queue=$1) AS jobs`, string(q)).Scan(&s.Paused, &s.Ready, &s.Scheduled, &s.Blocked, &s.Claimed, &s.Expired, &s.Failed, &now, &oldest)
	if err != nil {
		return Stats{}, err
	}
	if oldest.Valid {
		if oldest.InfinityModifier == pgtype.NegativeInfinity {
			s.Latency = math.MaxInt64
		} else {
			s.Latency = now.Sub(oldest.Time)
		}
	}
	return s, nil
}

// ClearReady deletes only unclaimed jobs already due at statement start.
// Blocked, scheduled, leased (including expired leases) and failed jobs survive.
func (q Admin) ClearReady(ctx context.Context, db record.Execer) (affected int64, err error) {
	defer observeChange(ctx, db, q, ClearReady, 0)(&affected, &err)
	// Migration 5 needs ClearReady during downgrade. The inner table's
	// admission_id shadows the fallback once migration 6 is installed.
	// Match only the row version visible at statement start so a new
	// admission of the same job during a lock wait survives.
	const remove = `DELETE FROM grail_jobs.pending p
 USING (SELECT NULL::bigint AS admission_id) legacy CROSS JOIN LATERAL (
 SELECT id,ctid` + readyRows + ` AND available_at<=statement_timestamp()
 ORDER BY admission_id,id FOR UPDATE
 ) s WHERE p.id=s.id AND p.ctid=s.ctid`
	observed, err := clearObserver(ctx, db)
	if err != nil {
		return 0, err
	}
	if observed != nil {
		result, err := q.observedClear(ctx, observed, remove, string(q))
		return result.count, err
	}
	tag, err := db.Exec(ctx, remove, string(q))
	return tag.RowsAffected(), err
}

// FailureID identifies one terminal failure. A retried job retains its job
// ID but receives a different FailureID if it fails again.
type FailureID int64

type Failure struct {
	ID          FailureID
	JobID       int64
	Attempts    int
	Priority    int32
	FailedAt    time.Time
	LastError   string
	EnqueuedAt  time.Time `json:",omitzero"`
	ScheduledAt time.Time `json:",omitzero"`
}

// Failures lists terminal executions by failure ID. Start with after=0,
// then pass the last ID returned. A fresh pass sees concurrent late commits.
func (q Admin) Failures(ctx context.Context, db record.DB, after FailureID, limit int) ([]Failure, error) {
	if after < 0 || limit < 1 {
		return nil, errors.New("job: expected a nonnegative cursor and positive limit")
	}
	rows, err := db.Query(ctx, `SELECT page.* FROM `+submissionDefaults+` CROSS JOIN LATERAL (
 SELECT failure_id,id,attempts,priority,failed_at,coalesce(last_error,''),enqueued_at,scheduled_at
 FROM grail_jobs.pending WHERE queue=$1 AND failure_id>$2 ORDER BY failure_id LIMIT $3) AS page
 ORDER BY page.failure_id`, string(q), after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Failure, error) {
		var f Failure
		var submitted, due pgtype.Timestamptz
		err := row.Scan(&f.ID, &f.JobID, &f.Attempts, &f.Priority, &f.FailedAt, &f.LastError, &submitted, &due)
		f.EnqueuedAt, f.ScheduledAt = submitted.Time.UTC(), due.Time.UTC()
		return f, err
	})
}

// Lock overlapping sets in job order. Recheck the failure identity after
// waiting so concurrent retries cannot affect a later failure of the same job.
const selectedFailures = `WITH selected AS (
 SELECT id,failure_id FROM grail_jobs.pending
 WHERE queue=$1 AND failure_id=ANY($2::bigint[]) ORDER BY id FOR UPDATE
) `

// Retry makes selected failures immediately eligible, resetting their
// attempt counters. The count excludes missing, duplicate and stale IDs.
func (q Admin) Retry(ctx context.Context, db record.Execer, ids ...FailureID) (affected int64, err error) {
	if len(ids) == 0 {
		return 0, nil
	}
	defer observeChange(ctx, db, q, RetryFailures, len(ids))(&affected, &err)
	tag, err := promotionExec(ctx, db, selectedFailures+`UPDATE grail_jobs.pending p
 SET attempts=0,last_error=NULL,failed_at=NULL,available_at=statement_timestamp()
 FROM selected s WHERE p.id=s.id AND p.failure_id=s.failure_id`, string(q), ids)
	return tag.RowsAffected(), err
}

// Discard permanently deletes only the selected failures in this queue.
func (q Admin) Discard(ctx context.Context, db record.Execer, ids ...FailureID) (affected int64, err error) {
	if len(ids) == 0 {
		return 0, nil
	}
	defer observeChange(ctx, db, q, DiscardFailures, len(ids))(&affected, &err)
	tag, err := promotionExec(ctx, db, selectedFailures+`DELETE FROM grail_jobs.pending p USING selected s
 WHERE p.id=s.id AND p.failure_id=s.failure_id`, string(q), ids)
	return tag.RowsAffected(), err
}

// TaskStatus excludes payloads and concurrency keys. LastRun is the latest
// retained scheduled instant successfully enqueued, regardless of completion.
type TaskStatus struct {
	Key      string
	Dynamic  bool
	Schedule string
	Queue    string
	Priority int32
	NextRun  time.Time
	LastRun  *time.Time
}

// RecurringTasks lists the database's configured schedules in key order.
func RecurringTasks(ctx context.Context, db record.DB) ([]TaskStatus, error) {
	rows, err := db.Query(ctx, `SELECT task_key,dynamic,schedule,queue,priority,next_at,
 (SELECT max(run_at) FROM grail_jobs.recurring_executions e WHERE e.task_key=t.task_key)
 FROM grail_jobs.recurring_tasks t ORDER BY task_key`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[TaskStatus])
}
