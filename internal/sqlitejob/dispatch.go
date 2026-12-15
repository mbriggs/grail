package sqlitejob

import (
	"context"
	"database/sql"
)

const dueSchedules = " FROM grail_jobs_pending WHERE admission='scheduled' AND available_at<=" + now
const expiredHolders = ` FROM grail_jobs_pending AS h WHERE reserved_until IS NOT NULL
 AND CASE WHEN token IS NULL THEN reserved_until ELSE available_at END<=` + now + `
 AND EXISTS(SELECT 1 FROM grail_jobs_pending WHERE key_digest=h.key_digest AND admission='blocked')`

// Probe without taking the writer. Recheck eligibility in the UPDATE so a
// concurrent renewal or dispatch between statements cannot lose a live slot.
func dispatch(ctx context.Context, db *sql.DB) error {
	var cutoff int64
	var expired bool
	if err := db.QueryRowContext(ctx, "SELECT CASE WHEN EXISTS(SELECT 1"+dueSchedules+") THEN "+now+" ELSE 0 END,"+
		"EXISTS(SELECT 1 FROM grail_jobs_pending WHERE admission='blocked') AND EXISTS(SELECT 1"+expiredHolders+")").Scan(&cutoff, &expired); err != nil {
		return err
	}
	if expired {
		// Move one holder per key. The release trigger promotes the best waiter.
		if _, err := db.ExecContext(ctx, `UPDATE grail_jobs_pending SET admission='blocked',token=NULL,reserved_until=NULL
   WHERE id IN (SELECT min(id)`+expiredHolders+` GROUP BY key_digest LIMIT 500)`); err != nil {
			return err
		}
	}
	for cutoff != 0 {
		ids, err := schedulePage(ctx, db, cutoff)
		if err != nil {
			return err
		}
		if len(ids) > 0 {
			if err := admit(ctx, db, ids, cutoff); err != nil {
				return err
			}
		}
		if len(ids) < 500 {
			break
		}
	}
	return nil
}

// An UPDATE with an ordered IN subquery still fires SQLite triggers in
// row ID order. Select the due page by time and admit it in priority order.
func schedulePage(ctx context.Context, db *sql.DB, cutoff int64) ([]int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM (
 SELECT id,priority FROM grail_jobs_pending WHERE admission='scheduled' AND available_at<=?
 ORDER BY available_at,priority,id LIMIT 500
 ) ORDER BY priority,id`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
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

func admit(ctx context.Context, db *sql.DB, ids []int64, cutoff int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE grail_jobs_pending SET admission='admit'
 WHERE id=? AND admission='scheduled' AND available_at<=? AND failed_at IS NULL`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		if _, err := stmt.ExecContext(ctx, id, cutoff); err != nil {
			return err
		}
	}
	return tx.Commit()
}
