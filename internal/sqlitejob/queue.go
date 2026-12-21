// Package sqlitejob implements SQLite job claims and lease fencing.
// External handlers run outside the writer transaction. An expired claim can run again.
package sqlitejob

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
)

type writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func Enqueue(ctx context.Context, tx writer, queue string, payload []byte) error {
	return EnqueueWith(ctx, tx, queue, payload, nil, time.Time{}, 0, jobrun.Concurrency{}, 0)
}

func EnqueueWith(ctx context.Context, tx writer, queue string, payload, environment []byte, at time.Time, priority int32, limit jobrun.Concurrency, batch int64) error {
	if batch != 0 || limit != (jobrun.Concurrency{}) {
		return EnqueueMany(ctx, tx, queue, environment, 1, func(int) (Submission, error) {
			return Submission{Payload: payload, At: at, Priority: priority, Limit: limit, Batch: batch}, nil
		})
	}
	due, err := DueMillis(at)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO grail_jobs_pending(queue,payload,environment,available_at,priority) VALUES(?,?,?,coalesce(?,"+now+"),?)", queue, payload, environment, due, priority)
	return err
}

// DueMillis returns NULL for immediate work and rounds future times up.
func DueMillis(at time.Time) (any, error) {
	// Round up so millisecond storage cannot make a future job eligible early.
	var due any
	if !at.IsZero() {
		if at.Year() < 1 || at.Year() > 9999 {
			return nil, ErrSchedule
		}
		ms := at.UnixMilli()
		if at.Nanosecond()%1_000_000 != 0 {
			ms++
		}
		due = ms
	}
	return due, nil
}

type Submission struct {
	At       time.Time
	Payload  []byte
	Limit    jobrun.Concurrency
	Batch    int64
	Priority int32
}

// EnqueueMany requires the caller to roll back all pages on error.
// Bound the number of payloads held in memory for each INSERT.
func EnqueueMany(ctx context.Context, tx writer, queue string, env []byte, n int, row func(int) (Submission, error)) error {
	const insert = "INSERT INTO grail_jobs_pending(queue,environment,payload,available_at,priority,key_digest,capacity,duration_ms,discard_conflict,batch_id) VALUES"
	const values = "(?1,?2,?,coalesce(?," + now + "),?,?,?,?,?,nullif(?,0)),"
	const page = 256
	args := make([]any, 2, 2+8*min(page, n))
	args[0], args[1] = queue, env
	for start := 0; start < n; start += page {
		count := min(page, n-start)
		args = args[:2]
		batched := false
		for i := range count {
			s, err := row(start + i)
			if err != nil {
				return err
			}
			due, err := DueMillis(s.At)
			if err != nil {
				return err
			}
			cols, err := LimitColumns(queue, s.Limit)
			if err != nil {
				return err
			}
			batched = batched || s.Batch != 0
			args = append(args, s.Payload, due, s.Priority, cols[0], cols[1], cols[2], cols[3], s.Batch)
		}
		stmt := insert + strings.TrimSuffix(strings.Repeat(values, count), ",")
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			if batched && strings.Contains(err.Error(), "batch already finished") {
				return errors.Join(jobrun.ErrBatchFinished, err)
			}
			return err
		}
	}
	return nil
}

// LimitColumns stores only the digest, including for recurring tasks.
func LimitColumns(queue string, limit jobrun.Concurrency) ([4]any, error) {
	c, err := limit.Normalize()
	if err != nil || c.Key == "" {
		return [4]any{}, err
	}
	ms := c.Duration.Milliseconds()
	if c.Duration%time.Millisecond != 0 {
		ms++
	}
	assert.That(c.Limit > 0 && ms > 0, "sqlitejob: concurrency reservation lost its limit or duration")
	return [4]any{c.Digest(queue), c.Limit, ms, c.DiscardOnConflict}, nil
}

type Claim struct {
	EnvironmentErr          error
	counts                  retryCounts
	Outcome                 *Outcome
	Queue                   string
	token                   string
	Payload                 []byte
	Environment             []byte
	Progress                []byte
	EnqueuedAt, ScheduledAt sql.NullInt64
	Attempt                 int
	ID                      int64
	BatchID                 int64
	Priority                int32
	keyed                   bool
}

func (c Claim) Resumptions() int { return c.counts[""] }

const (
	NowSQL   = jobrun.SQLiteNow
	now      = NowSQL
	deadline = now + "+?"
	owned    = " WHERE id=? AND token=? AND available_at>" + now
)

const claimUpdate = `UPDATE grail_jobs_pending
 SET token=?, attempts=attempts+1, available_at=` + deadline + `
 WHERE id=`

// A ready row may have a live claim. Keep its deadline check in the
// UPDATE so the writer decides expiry even during a competing acknowledgement.
const unpaused = `NOT EXISTS (SELECT 1 FROM grail_jobs_pauses WHERE queue=?3)`
const readyRows = `SELECT 1 FROM grail_jobs_pending INDEXED BY grail_jobs_ready
   WHERE queue=?3 AND failed_at IS NULL AND admission='ready'`

const readyQueue = unpaused + " AND EXISTS(" + readyRows + ")"

const candidate = `CASE WHEN ` + unpaused + ` AND EXISTS(` + readyRows + ` AND available_at<=` + now + `)
 THEN coalesce(
   (SELECT id FROM (SELECT id,priority,available_at FROM grail_jobs_pending INDEXED BY grail_jobs_priority
     WHERE queue=?3 AND failed_at IS NULL AND admission='ready' ORDER BY priority,id LIMIT 128)
    WHERE available_at<=` + now + ` ORDER BY priority,id LIMIT 1),
   CASE WHEN
     (SELECT priority FROM grail_jobs_pending INDEXED BY grail_jobs_priority
      WHERE queue=?3 AND failed_at IS NULL AND admission='ready' ORDER BY priority LIMIT 1) =
     (SELECT priority FROM grail_jobs_pending INDEXED BY grail_jobs_priority
      WHERE queue=?3 AND failed_at IS NULL AND admission='ready' ORDER BY priority DESC LIMIT 1)
   THEN (SELECT min(id) FROM grail_jobs_pending INDEXED BY grail_jobs_ready
     WHERE queue=?3 AND failed_at IS NULL AND admission='ready' AND available_at<=` + now + `)
   ELSE (SELECT id FROM grail_jobs_pending INDEXED BY grail_jobs_ready
    WHERE queue=?3 AND failed_at IS NULL AND admission='ready' AND available_at<=` + now + `
    ORDER BY priority,id LIMIT 1) END) END`

const returning = " RETURNING id,attempts,payload,retry_counts,continuation,priority,queue,enqueued_at,scheduled_at,environment,coalesce(batch_id,0),key_digest IS NOT NULL"
const claimSQL = claimUpdate + candidate + returning

func (c *Claim) scan(row *sql.Row) error {
	return row.Scan(&c.ID, &c.Attempt, &c.Payload, &c.counts, &c.Progress, &c.Priority, &c.Queue, &c.EnqueuedAt, &c.ScheduledAt, &c.Environment, &c.BatchID, &c.keyed)
}

// Take checks eligibility and updates the lease in one writer turn.
// A due job among the first 128 in priority order beats every later
// candidate. Otherwise select the best due job from the time index.
func Take(ctx context.Context, db *sql.DB, queue string) (Claim, error) {
	return single(queue).Take(ctx, db, nil)
}

var ErrLost = jobrun.ErrClaimLost

// Renew must acquire the writer before sampling the database clock.
func (c Claim) Renew(ctx context.Context, db writer) error {
	return c.apply(ctx, db, "UPDATE grail_jobs_pending SET available_at="+deadline, jobrun.Lease.Milliseconds())
}

// Release returns interrupted work after the handler has stopped. Reuse
// the attempt budget, never the claim token.
func (c Claim) Release(ctx context.Context, db writer) error {
	return c.release(ctx, db, nil)
}

func (c Claim) release(ctx context.Context, db writer, progress []byte) error {
	return c.apply(ctx, db, "UPDATE grail_jobs_pending SET continuation=coalesce(?,continuation), available_at="+now+", token=NULL, attempts=attempts-1, reserved_until="+now+"+duration_ms", progress)
}

// Finish can share a transaction with the handler's database effects.
// Roll that transaction back on failure, including ErrLost.
func (c Claim) Finish(ctx context.Context, tx writer) error {
	return c.acknowledge(ctx, tx, true, "DELETE FROM grail_jobs_pending")
}

func (c Claim) apply(ctx context.Context, tx writer, statement string, args ...any) error {
	if c.token == "" {
		return ErrLost
	}
	result, err := tx.ExecContext(ctx, statement+owned, append(args, c.ID, c.token)...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return ErrLost
	}
	return err
}

// Selector binds the registered queue names once. Each poll compares at
// most one eligible candidate per name in the same statement as the lease.
type Selector struct {
	query string
	names string
	probe string
}

func single(queue string) Selector {
	return Selector{claimSQL, queue, dispatchProbe + "," + readyQueue}
}

func NewSelector(names []string, global bool) (Selector, error) {
	encoded, err := json.Marshal(names)
	if err != nil {
		return Selector{}, err
	}
	order := "selected.key"
	if global {
		order = "p.priority,p.id"
	}
	query := claimUpdate + `(SELECT p.id FROM json_each(?3) AS selected
 CROSS JOIN grail_jobs_pending AS p ON p.id=` + strings.ReplaceAll(candidate, "?3", "selected.value") +
		" ORDER BY " + order + " LIMIT 1)" + returning
	probe := dispatchProbe + ",EXISTS(SELECT 1 FROM json_each(?3) AS selected WHERE " +
		strings.ReplaceAll(readyQueue, "?3", "selected.value") + ")"
	return Selector{query, string(encoded), probe}, nil
}

func (s Selector) Take(ctx context.Context, db *sql.DB, promote func(Promotion)) (Claim, error) {
	if err := s.dispatch(ctx, db, promote); err != nil {
		return Claim{}, err
	}
	c := Claim{token: rand.Text()}
	err := c.scan(db.QueryRowContext(ctx, s.query, c.token, jobrun.Lease.Milliseconds(), s.names))
	if err != nil {
		return Claim{}, err
	}
	return c, nil
}
