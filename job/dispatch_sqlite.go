package job

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/sqlrow"
)

const sqliteDueSchedules = " FROM grail_jobs_pending WHERE admission='scheduled' AND available_at<=" + sqliteNow

// Deadlines are integer milliseconds. Comparing to the fractional clock
// has the same boundary as truncating it. CAST on the right makes SQLite
// scan the whole expression index instead of seeking to the deadline.
const sqliteExpired = `h.reserved_until IS NOT NULL
 AND CASE WHEN h.token IS NULL THEN h.reserved_until ELSE h.available_at END<=unixepoch('subsec')*1000
 AND EXISTS(SELECT 1 FROM grail_jobs_pending w WHERE w.key_digest=h.key_digest
 AND w.admission='blocked' AND (?1='' OR w.queue=?1))`

// Probe the deadline index even when most reservations are live. Grouping
// via the key index would scan every live holder on idle worker polls.
const sqliteExpiredPage = `SELECT min(h.id) FROM grail_jobs_pending h INDEXED BY grail_jobs_expiry WHERE ` + sqliteExpired + `
 GROUP BY h.key_digest ORDER BY h.key_digest LIMIT ?2`

const sqliteReleasePage = `UPDATE grail_jobs_pending AS h SET admission='blocked',token=NULL,reserved_until=NULL
 WHERE h.id IN (SELECT value FROM json_each(?2)) AND ` + sqliteExpired

type sqlitePage struct {
	promote            func(sqlitePromotion)
	queue              string
	scheduled, holders []int64
	cutoff             int64
	ready              bool
}

// Workers drain the schedules due at the initial probe, in bounded writer
// turns. A standalone dispatcher takes just one page per call.
func (s sqliteSelector) dispatch(ctx context.Context, db *sql.DB, promote func(sqlitePromotion)) error {
	const size = 500
	p, err := sqlitePlan(ctx, db, "", size, false, &s)
	// An admission or release can make a job eligible during this poll.
	// Otherwise an empty snapshot needs no writer. The UPDATE still
	// rechecks eligibility and chooses the winner under the write lock.
	if err == nil && !p.ready && len(p.scheduled) == 0 && len(p.holders) == 0 {
		return sql.ErrNoRows
	}
	p.promote = promote
	for n := 0; err == nil && n < jobrun.MaxPages; n++ {
		if err = ctx.Err(); err != nil {
			return err
		}
		if _, _, err = p.apply(ctx, db); err != nil || len(p.scheduled) < size {
			return err
		}
		p.holders = nil
		p.scheduled, err = sqliteSchedulePage(ctx, db, "", p.cutoff, size)
	}
	if err == nil {
		return jobrun.ErrWorkLimit
	}
	return err
}

// dispatchClaims returns schedules processed and reservations released separately.
func sqliteDispatchClaims(ctx context.Context, db *sql.DB, queue string, size int, onlyBlocked bool, promote func(sqlitePromotion)) (int, int64, error) {
	p, err := sqlitePlan(ctx, db, queue, size, onlyBlocked, nil)
	if err != nil {
		return 0, 0, err
	}
	p.promote = promote
	return p.apply(ctx, db)
}

const sqliteDispatchProbe = "SELECT CASE WHEN NOT ?2 AND EXISTS(SELECT 1" + sqliteDueSchedules + " AND (?1='' OR queue=?1)) THEN " + sqliteNow + " ELSE 0 END," +
	"EXISTS(SELECT 1 FROM grail_jobs_pending WHERE admission='blocked' AND (?1='' OR queue=?1))"

// A worker checks its selected queues in the same read as global dispatch.
// The standalone dispatcher only needs the schedule and reservation probes.
func sqlitePlan(ctx context.Context, db *sql.DB, queue string, size int, onlyBlocked bool, s *sqliteSelector) (sqlitePage, error) {
	p := sqlitePage{queue: queue}
	var blocked bool
	var err error
	if s == nil {
		err = db.QueryRowContext(ctx, sqliteDispatchProbe, queue, onlyBlocked).Scan(&p.cutoff, &blocked)
	} else {
		err = db.QueryRowContext(ctx, s.probe, queue, onlyBlocked, s.names).Scan(&p.cutoff, &blocked, &p.ready)
	}
	if err != nil {
		return p, err
	}
	if p.cutoff != 0 {
		p.scheduled, err = sqliteSchedulePage(ctx, db, queue, p.cutoff, size)
		if err != nil {
			return p, err
		}
	}
	if blocked {
		p.holders, err = sqliteSelectIDs(ctx, db, sqliteExpiredPage, queue, size)
	}
	return p, err
}

// An UPDATE with an ordered IN subquery still fires SQLite triggers in
// row ID order. Select the due page by time and admit it in priority order.
func sqliteSchedulePage(ctx context.Context, db *sql.DB, queue string, cutoff int64, size int) ([]int64, error) {
	return sqliteSelectIDs(ctx, db, `SELECT id FROM (
 SELECT id,priority FROM grail_jobs_pending WHERE admission='scheduled' AND available_at<=?1 AND (?2='' OR queue=?2)
 ORDER BY available_at,priority,id LIMIT ?3
 ) ORDER BY priority,id`, cutoff, queue, size)
}

func sqliteSelectIDs(ctx context.Context, db *sql.DB, query string, args ...any) (_ []int64, failure error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Recheck both sides of the handoff under the writer. A renewal, a
// cleared waiter or another dispatcher can invalidate the entire page.
func (p sqlitePage) apply(ctx context.Context, db *sql.DB) (_ int, _ int64, failure error) {
	if len(p.holders)+len(p.scheduled) == 0 {
		return 0, 0, nil
	}
	var ids []byte
	if len(p.holders) > 0 {
		var err error
		ids, err = json.Marshal(p.holders)
		if err != nil {
			return 0, 0, err
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer sqlrow.Rollback(tx, &failure)
	if p.promote != nil {
		if watchPromotionsErr := sqliteWatchPromotions(ctx, tx); watchPromotionsErr != nil {
			return 0, 0, watchPromotionsErr
		}
	}
	assert.Equal(len(ids) > 0, len(p.holders) > 0, "job: release set differs from selected holders")
	released, err := p.releaseHolders(ctx, tx, ids)
	if err != nil {
		return 0, 0, err
	}
	n, err := p.admit(ctx, tx)
	if err != nil {
		return 0, 0, err
	}
	assert.That(n <= len(p.scheduled), "job: admissions exceed scheduled jobs")
	var promotions []sqlitePromotion
	if p.promote != nil {
		promotions, err = sqliteReadPromotions(ctx, tx)
		if err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	for _, promotion := range promotions {
		p.promote(promotion)
	}
	return n, released, nil
}

func (p sqlitePage) admit(ctx context.Context, tx *sql.Tx) (_ int, failure error) {
	if len(p.scheduled) == 0 {
		return 0, nil
	}
	stmt, err := tx.PrepareContext(ctx, `UPDATE grail_jobs_pending SET admission='admit'
 WHERE id=?1 AND admission='scheduled' AND available_at<=?2 AND failed_at IS NULL AND (?3='' OR queue=?3)`)
	if err != nil {
		return 0, err
	}
	defer func() { errtree.Append(&failure, stmt.Close()) }()
	var n int
	for _, id := range p.scheduled {
		result, err := stmt.ExecContext(ctx, id, p.cutoff, p.queue)
		if err != nil {
			return 0, err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if changed < 0 || changed > 1 {
			return 0, errSQLiteHolderCount
		}
		n += int(changed)
	}
	return n, nil
}

// promotion identifies the actual winner of a reservation transfer.
// A queue-scoped dispatch can release a waiter in another queue.
type sqlitePromotion struct {
	Queue  string
	Digest string
	ID     int64
}

// UPDATE RETURNING sees the expired holder, not the waiter selected by
// the release trigger. Observe the latter only on nonempty observed pages.
// Both TEMP objects are removed before commit or by rollback.
const sqliteWatchPromotionsSQL = `CREATE TEMP TABLE grail_job_promotions(id INTEGER,queue TEXT,digest TEXT);
CREATE TEMP TRIGGER grail_job_promoted AFTER UPDATE OF admission ON main.grail_jobs_pending
 WHEN old.admission='blocked' AND new.admission='ready'
 BEGIN
 INSERT INTO grail_job_promotions VALUES(new.id,new.queue,lower(hex(new.key_digest)));
 END`

// watchPromotions and readPromotions bracket a write in one transaction.
// Discard the captured rows on rollback.
func sqliteWatchPromotions(ctx context.Context, tx sqliteWriter) error {
	_, err := tx.ExecContext(ctx, sqliteWatchPromotionsSQL)
	return err
}

func sqliteReadPromotions(ctx context.Context, tx interface {
	sqliteWriter
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (_ []sqlitePromotion, failure error) {
	rows, err := tx.QueryContext(ctx, "SELECT id,queue,digest FROM temp.grail_job_promotions ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	var out []sqlitePromotion
	for rows.Next() {
		var p sqlitePromotion
		if scanErr := rows.Scan(&p.ID, &p.Queue, &p.Digest); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, p)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, rowsErr
	}
	_, err = tx.ExecContext(ctx, "DROP TRIGGER temp.grail_job_promoted; DROP TABLE temp.grail_job_promotions")
	return out, err
}

var errSQLiteHolderCount = errors.New("job: invalid released holder count")

func (p sqlitePage) releaseHolders(ctx context.Context, tx *sql.Tx, ids []byte) (int64, error) {
	var released int64
	if len(p.holders) > 0 {
		result, err := tx.ExecContext(ctx, sqliteReleasePage, p.queue, string(ids))
		if err != nil {
			return 0, err
		}
		released, err = result.RowsAffected()
		if err == nil && (released < 0 || released > int64(len(p.holders))) {
			return 0, errSQLiteHolderCount
		}
		if err != nil {
			return 0, err
		}
	}
	return released, nil
}
