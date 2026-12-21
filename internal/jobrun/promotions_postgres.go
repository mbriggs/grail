//go:build !grail_sqlite

package jobrun

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record/pg"
)

// ObservePromotions reports jobs released by triggers in work. The caller owns
// tx. Nested operations share the outer capture to avoid duplicate events.
func ObservePromotions(ctx context.Context, tx pgx.Tx, work func(pgx.Tx) error, emit func(context.Context, string, int64, []byte, bool)) error {
	var started bool
	err := tx.QueryRow(ctx, `SELECT CASE WHEN
 has_database_privilege(current_database(),'TEMP')
 AND current_setting('grail_jobs.capture_promotions',true) IS DISTINCT FROM 'on'
 THEN set_config('grail_jobs.capture_promotions','on',true)='on'
 ELSE false END`).Scan(&started)
	if err != nil {
		return err
	}
	if !started {
		return work(tx)
	}
	// Register before application callbacks. A panic in an after-commit
	// callback must not hide an already committed promotion.
	var deliver func(bool)
	managedErr := pg.AfterCommit(tx, func() {
		if deliver != nil {
			deliver(false)
		}
	})
	if managedErr != nil && !errors.Is(managedErr, pg.ErrUnmanagedTransaction) {
		return managedErr
	}
	err = work(tx)
	if errtree.Exact(err, ErrGraceExpired) || (err != nil && tx.Conn().PgConn().TxStatus() != 'T') {
		return err
	}
	rows, readErr := tx.Query(ctx, "SELECT digest,job_id,queue FROM grail_jobs.drain_promotions()")
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	type promotion struct {
		queue string
		key   []byte
		id    int64
	}
	changes, readErr := pgx.CollectRows(rows, func(row pgx.CollectableRow) (promotion, error) {
		var change promotion
		scanErr := row.Scan(&change.key, &change.id, &change.queue)
		return change, scanErr
	})
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	deliver = func(nested bool) {
		notify := context.WithoutCancel(ctx)
		for _, r := range changes {
			emit(notify, r.queue, r.id, r.key, nested)

		}
	}
	if managedErr != nil {
		deliver(true)
	}
	return nil
}
