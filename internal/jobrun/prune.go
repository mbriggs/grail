package jobrun

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// MaintenanceKey connects admin operations to the same observer as worker polls.
type MaintenanceKey struct{}
type MaintenanceObserver struct {
	Pruned  func(context.Context, int64, error)
	Cleared func(context.Context, int, int64, error, time.Duration, bool)
}

func Maintenance(ctx context.Context) MaintenanceObserver {
	o, _ := ctx.Value(MaintenanceKey{}).(MaintenanceObserver)
	return o
}

// PruneProcesses removes one page of stale registrations. Claims are fenced
// separately by their own tokens and deadlines.
func PruneProcesses[T interface{ RowsAffected() int64 }](ctx context.Context, exec func(context.Context, string, ...any) (T, error), size int) (int64, error) {
	if size <= 0 {
		return 0, errors.New("job: expected a positive prune size")
	}
	tag, err := exec(ctx, `DELETE FROM grail_jobs.processes WHERE id IN (
 SELECT id FROM grail_jobs.processes WHERE expires_at<=statement_timestamp()
 ORDER BY expires_at,id LIMIT $1 FOR UPDATE SKIP LOCKED)`, size)
	n := tag.RowsAffected()
	if notify := Maintenance(ctx).Pruned; notify != nil {
		notify(ctx, n, err)
	}
	return n, err
}

// SQLitePruneProcesses removes at most size expired registrations.
// It never changes a job's token or lease.
func SQLitePruneProcesses(ctx context.Context, db *sql.DB, size int) (int64, error) {
	if size <= 0 {
		return 0, errors.New("job: expected a positive prune size")
	}
	result, err := db.ExecContext(ctx, `DELETE FROM grail_jobs_processes WHERE id IN (
 SELECT id FROM grail_jobs_processes WHERE expires_at<=`+SQLiteNow+` ORDER BY expires_at,id LIMIT ?)`, size)
	var n int64
	if err == nil {
		n, err = result.RowsAffected()
	}
	if notify := Maintenance(ctx).Pruned; notify != nil {
		notify(ctx, n, err)
	}
	return n, err
}
