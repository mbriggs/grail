package jobrun

import (
	"context"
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

type pruneExec func(context.Context, string, ...any) (int64, error)

// PruneProcesses removes one page of stale registrations without changing leases.
func PruneProcesses(ctx context.Context, exec pruneExec, size int) (int64, error) {
	return prune(ctx, exec, `DELETE FROM grail_jobs.processes WHERE id IN (
 SELECT id FROM grail_jobs.processes WHERE expires_at<=statement_timestamp()
 ORDER BY expires_at,id LIMIT $1 FOR UPDATE SKIP LOCKED)`, size)
}

func SQLitePruneProcesses(ctx context.Context, exec pruneExec, size int) (int64, error) {
	return prune(ctx, exec, `DELETE FROM grail_jobs_processes WHERE id IN (
 SELECT id FROM grail_jobs_processes WHERE expires_at<=`+SQLiteNow+` ORDER BY expires_at,id LIMIT ?)`, size)
}

func prune(ctx context.Context, exec pruneExec, query string, size int) (int64, error) {
	if size <= 0 {
		return 0, errors.New("job: expected a positive prune size")
	}
	n, err := exec(ctx, query, size)
	if notify := Maintenance(ctx).Pruned; notify != nil {
		notify(ctx, n, err)
	}
	return n, err
}
