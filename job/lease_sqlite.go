package job

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/sqlite"
)

type sqliteWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func sqliteEnqueueWith(ctx context.Context, tx sqliteWriter, queue string, payload, environment []byte, at time.Time, within time.Duration, priority int32, limit jobrun.Concurrency, batch int64) error {
	if batch != 0 || within != 0 || limit != (jobrun.Concurrency{}) {
		return sqliteEnqueueMany(ctx, tx, queue, environment, 1, func(int) (sqliteSubmission, error) {
			return sqliteSubmission{Payload: payload, At: at, Within: within, Priority: priority, Limit: limit, Batch: batch}, nil
		})
	}
	due, err := sqliteDueMillis(at)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO grail_jobs_pending(queue,payload,environment,available_at,priority) VALUES(?1,?2,?3,coalesce(?4,"+sqliteNow+"),?5)", queue, payload, environment, due, priority)
	return err
}

// sqliteStartWithin returns milliseconds, rounded up, or NULL without a limit.
func sqliteStartWithin(d time.Duration) (any, error) {
	if d == 0 {
		return nil, nil //nolint:nilnil // NULL is the value for no limit.
	}
	ms := d.Milliseconds()
	if d%time.Millisecond > 0 {
		ms++
	}
	return ms, jobrun.ValidStartWithin(d)
}

// dueMillis returns NULL for immediate work and rounds future times up.
func sqliteDueMillis(at time.Time) (any, error) {
	// Round up so millisecond storage cannot make a future job eligible early.
	var due any
	if !at.IsZero() {
		if at.Year() < 1 || at.Year() > 9999 {
			return nil, errSQLiteSchedule
		}
		ms := at.UnixMilli()
		if at.Nanosecond()%1_000_000 != 0 {
			ms++
		}
		due = ms
	}
	return due, nil
}

type sqliteSubmission struct {
	At       time.Time
	Within   time.Duration
	Payload  []byte
	Limit    jobrun.Concurrency
	Batch    int64
	Priority int32
}

// enqueueMany requires the caller to roll back all pages on error.
// Bound the number of payloads held in memory for each INSERT.
func sqliteEnqueueMany(ctx context.Context, tx sqliteWriter, queue string, env []byte, n int, row func(int) (sqliteSubmission, error)) error {
	const page = 256
	rows := make([]sqliteSubmission, 0, min(page, n))
	for start := 0; start < n; start += page {
		rows = rows[:0]
		for i := range min(page, n-start) {
			s, err := row(start + i)
			if err != nil {
				return err
			}
			rows = append(rows, s)
		}
		if err := sqliteEnqueuePage(ctx, tx, queue, env, rows); err != nil {
			return err
		}
	}
	return nil
}

func sqliteEnqueuePage(ctx context.Context, tx sqliteWriter, queue string, env []byte, rows []sqliteSubmission) error {
	columns, values := "", "(?1,?2,?,coalesce(?,"+sqliteNow+"),?,?,?,?,?,nullif(?,0)"
	// Name start_by only for a limit, so other jobs can be queued before its migration has run.
	limited := slices.ContainsFunc(rows, func(s sqliteSubmission) bool { return s.Within != 0 })
	if limited {
		columns, values = ",start_by", values+",coalesce(?,"+sqliteNow+")+?"
	}
	args := make([]any, 2, 2+10*len(rows))
	args[0], args[1] = queue, env
	batched := false
	for _, s := range rows {
		batched = batched || s.Batch != 0
		row, err := s.args(queue, limited)
		if err != nil {
			return err
		}
		args = append(args, row...)
	}
	stmt := "INSERT INTO grail_jobs_pending(queue,environment,payload,available_at,priority,key_digest,capacity,duration_ms,discard_conflict,batch_id" + columns +
		") VALUES" + strings.TrimSuffix(strings.Repeat(values+"),", len(rows)), ",")
	_, err := tx.ExecContext(ctx, stmt, args...)
	if err != nil && batched && strings.Contains(err.Error(), "batch already finished") {
		return errors.Join(jobrun.ErrBatchFinished, err)
	}
	return err
}

func (s sqliteSubmission) args(queue string, limited bool) ([]any, error) {
	due, err := sqliteDueMillis(s.At)
	if err != nil {
		return nil, err
	}
	cols, err := sqliteLimitColumns(queue, s.Limit)
	if err != nil {
		return nil, err
	}
	args := []any{s.Payload, due, s.Priority, cols[0], cols[1], cols[2], cols[3], s.Batch}
	if !limited {
		return args, nil
	}
	within, err := sqliteStartWithin(s.Within)
	return append(args, due, within), err
}

// limitColumns stores only the digest, including for recurring tasks.
func sqliteLimitColumns(queue string, limit jobrun.Concurrency) ([4]any, error) {
	c, err := limit.Normalize()
	if err != nil || c.Key == "" {
		return [4]any{}, err
	}
	ms := c.Duration.Milliseconds()
	if c.Duration%time.Millisecond != 0 {
		ms++
	}
	assert.That(c.Limit > 0 && ms > 0, "job: concurrency reservation lost its limit or duration")
	return [4]any{c.Digest(queue), c.Limit, ms, int(c.OnConflict)}, nil
}

type sqliteLease struct {
	EnvironmentErr          error
	counts                  sqliteRetryCounts
	Outcome                 *sqliteClaimOutcome
	Queue                   string
	token                   string
	granted                 time.Time // No later than the database granted the lease.
	task                    int64     // The recurring task that queued it, or 0.
	Payload                 []byte
	Environment             []byte
	Progress                []byte
	EnqueuedAt, ScheduledAt sql.NullInt64
	Attempt                 int
	ID                      int64
	BatchID                 int64
	Priority                int32
	keyed                   bool
	late                    bool   // Too late to start, and nothing of it is done.
	unclear                 bool   // Late, with a call of unknown outcome.
	kept                    []byte // Progress to store with a job that fails.
}

func (c sqliteLease) resumptions() int { return c.counts[""] }

const (
	sqliteNow      = jobrun.SQLiteNow
	sqliteDeadline = sqliteNow + "+?"
	sqliteOwned    = " WHERE id=? AND token=? AND available_at>" + sqliteNow
	// Only for a job whose handler never started.
	sqliteUnstarted = " WHERE id=? AND token=? AND failed_at IS NULL"
	sqliteRelease   = "UPDATE grail_jobs_pending SET continuation=coalesce(?,continuation), available_at=" + sqliteNow + ", token=NULL, attempts=attempts-1, reserved_until=" + sqliteNow + "+duration_ms"
)

const sqliteClaimUpdate = `UPDATE grail_jobs_pending
 SET token=?, attempts=attempts+1, available_at=` + sqliteDeadline + `
 WHERE id=`

// A ready row may have a live claim. Keep its deadline check in the
// UPDATE so the writer decides expiry even during a competing acknowledgement.
const sqliteUnpaused = `NOT EXISTS (SELECT 1 FROM grail_jobs_pauses WHERE queue=?3)`
const sqliteReadyRows = `SELECT 1 FROM grail_jobs_pending INDEXED BY grail_jobs_ready
   WHERE queue=?3 AND failed_at IS NULL AND admission='ready'`

const sqliteReadyQueue = sqliteUnpaused + " AND EXISTS(" + sqliteReadyRows + ")"

// The claim checks eligibility and updates the lease in one writer turn.
// A due job among the first 128 in priority order beats every later
// candidate. Otherwise select the best due job from the time index.
const sqliteCandidate = `CASE WHEN ` + sqliteUnpaused + ` AND EXISTS(` + sqliteReadyRows + ` AND available_at<=` + sqliteNow + `)
 THEN coalesce(
   (SELECT id FROM (SELECT id,priority,available_at FROM grail_jobs_pending INDEXED BY grail_jobs_priority
     WHERE queue=?3 AND failed_at IS NULL AND admission='ready' ORDER BY priority,id LIMIT 128)
    WHERE available_at<=` + sqliteNow + ` ORDER BY priority,id LIMIT 1),
   CASE WHEN
     (SELECT priority FROM grail_jobs_pending INDEXED BY grail_jobs_priority
      WHERE queue=?3 AND failed_at IS NULL AND admission='ready' ORDER BY priority LIMIT 1) =
     (SELECT priority FROM grail_jobs_pending INDEXED BY grail_jobs_priority
      WHERE queue=?3 AND failed_at IS NULL AND admission='ready' ORDER BY priority DESC LIMIT 1)
   THEN (SELECT min(id) FROM grail_jobs_pending INDEXED BY grail_jobs_ready
     WHERE queue=?3 AND failed_at IS NULL AND admission='ready' AND available_at<=` + sqliteNow + `)
   ELSE (SELECT id FROM grail_jobs_pending INDEXED BY grail_jobs_ready
    WHERE queue=?3 AND failed_at IS NULL AND admission='ready' AND available_at<=` + sqliteNow + `
    ORDER BY priority,id LIMIT 1) END) END`

const sqliteReturning = " RETURNING id,attempts,payload,retry_counts,continuation,priority,queue,enqueued_at,scheduled_at,environment,coalesce(batch_id,0),key_digest IS NOT NULL,coalesce(task_id,0),coalesce(start_by<" + sqliteNow + " AND continuation IS NULL,0),CASE WHEN start_by<" + sqliteNow + " THEN EXISTS(SELECT 1 FROM grail_jobs_effects e WHERE e.job_id=grail_jobs_pending.id AND e.finished_at IS NULL) ELSE 0 END"
const sqliteClaim = sqliteClaimUpdate + sqliteCandidate + sqliteReturning

func (c *sqliteLease) scan(row *sql.Row) error {
	return row.Scan(&c.ID, &c.Attempt, &c.Payload, &c.counts, &c.Progress, &c.Priority, &c.Queue, &c.EnqueuedAt, &c.ScheduledAt, &c.Environment, &c.BatchID, &c.keyed, &c.task, &c.late, &c.unclear)
}

// renew must acquire the writer before sampling the database clock.
func (c sqliteLease) renew(ctx context.Context, db sqliteWriter) error {
	return c.apply(ctx, db, "UPDATE grail_jobs_pending SET available_at="+sqliteDeadline, jobrun.Lease.Milliseconds())
}

// refund returns a job whose handler never started, with its attempt. The claim may have
// expired while it waited for the writer. While the token is there, nobody else took the
// job, and the next claim checks its deadline and any pause again.
func (c sqliteLease) refund(ctx context.Context, db sqliteWriter) error {
	return c.applyWhere(ctx, db, sqliteRelease, sqliteUnstarted, nil)
}

// release returns interrupted work after the handler has stopped. Reuse
// the attempt budget, never the claim token.
func (c sqliteLease) release(ctx context.Context, db sqliteWriter) error {
	return c.releaseWithProgress(ctx, db, nil)
}

func (c sqliteLease) releaseWithProgress(ctx context.Context, db sqliteWriter, progress []byte) error {
	return c.apply(ctx, db, sqliteRelease, progress)
}

// complete can share a transaction with the handler's database effects.
// Roll that transaction back on failure, including errLost.
func (c sqliteLease) complete(ctx context.Context, tx sqliteWriter) error {
	return c.acknowledge(ctx, tx, true, "DELETE FROM grail_jobs_pending")
}

// succeed completes a job that did its work, and keeps the time for its recurring task.
func (c sqliteLease) succeed(ctx context.Context, db sqliteWriter) error {
	if c.task == 0 {
		return c.complete(ctx, db)
	}
	if pool, ok := db.(*sql.DB); ok {
		_, err := sqliteTransaction(ctx, pool, func(tx *sqlite.Tx) (struct{}, error) { return struct{}{}, c.succeed(ctx, tx) })
		return err
	}
	if err := c.complete(ctx, db); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `INSERT INTO grail_jobs_task_successes(task_id,succeeded_at)
 SELECT id,`+sqliteNow+` FROM grail_jobs_recurring_tasks WHERE id=?
 ON CONFLICT(task_id) DO UPDATE SET succeeded_at=max(succeeded_at,excluded.succeeded_at)`, c.task)
	return err
}

func (c sqliteLease) apply(ctx context.Context, tx sqliteWriter, statement string, args ...any) error {
	return c.applyWhere(ctx, tx, statement, sqliteOwned, args...)
}

func (c sqliteLease) applyWhere(ctx context.Context, tx sqliteWriter, statement, where string, args ...any) error {
	if c.token == "" {
		return ErrClaimLost
	}
	result, err := tx.ExecContext(ctx, statement+where, append(args, c.ID, c.token)...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return ErrClaimLost
	}
	return err
}

// selector binds the registered queue names once. Each poll compares at
// most one eligible candidate per name in the same statement as the lease.
type sqliteSelector struct {
	query string
	names string
	probe string
}

func sqliteSingle(queue string) sqliteSelector {
	return sqliteSelector{sqliteClaim, queue, sqliteDispatchProbe + "," + sqliteReadyQueue}
}

func sqliteNewSelector(names []string, global bool) (sqliteSelector, error) {
	encoded, err := json.Marshal(names)
	if err != nil {
		return sqliteSelector{}, err
	}
	order := "selected.key"
	if global {
		order = "p.priority,p.id"
	}
	query := sqliteClaimUpdate + `(SELECT p.id FROM json_each(?3) AS selected
 CROSS JOIN grail_jobs_pending AS p ON p.id=` + strings.ReplaceAll(sqliteCandidate, "?3", "selected.value") +
		" ORDER BY " + order + " LIMIT 1)" + sqliteReturning
	probe := sqliteDispatchProbe + ",EXISTS(SELECT 1 FROM json_each(?3) AS selected WHERE " +
		strings.ReplaceAll(sqliteReadyQueue, "?3", "selected.value") + ")"
	return sqliteSelector{query, string(encoded), probe}, nil
}

func (s sqliteSelector) take(ctx context.Context, db *sql.DB, promote func(sqlitePromotion)) (sqliteLease, error) {
	if err := s.dispatch(ctx, db, promote); err != nil {
		return sqliteLease{}, err
	}
	// Time the claim from when it has a connection, which another job may have held for long.
	conn, err := db.Conn(ctx)
	if err != nil {
		return sqliteLease{}, err
	}
	c := sqliteLease{token: rand.Text(), granted: time.Now()}
	err = c.scan(conn.QueryRowContext(ctx, s.query, c.token, jobrun.Lease.Milliseconds(), s.names))
	if err = errors.Join(err, conn.Close()); err != nil {
		return sqliteLease{}, err
	}
	return c, nil
}
