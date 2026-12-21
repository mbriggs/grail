//go:build !grail_sqlite

package pg_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func postgresDestruction(t *testing.T, db *pgxpool.Pool, name job.Queue[destruction]) destructionRun {
	ctx := t.Context()
	runner := job.Runner[destruction]{Queue: name, Rules: []job.Rule[destruction]{
		{Name: "fault", Match: isLineFault, Wait: job.Fixed(0, 0)},
	}}
	adapt := func(tx pgx.Tx) destructionTx {
		return destructionTx{
			forUpdate: " FOR UPDATE",
			exec:      func(q string, args ...any) error { _, err := tx.Exec(ctx, q, args...); return err },
			ids: func(q string, args ...any) ([]int, error) {
				rows, err := tx.Query(ctx, q, args...)
				if err != nil {
					return nil, err
				}
				return pgx.CollectRows(rows, pgx.RowTo[int])
			},
			enqueue: func(batch destruction) error { return runner.Queue.Enqueue(ctx, pgdb.WrapTx(tx), batch) },
		}
	}
	return destructionRun{
		begin: func(fn func(destructionTx) error) error {
			return pgdb.TransactionFunc(ctx, db, func(tx pgx.Tx) error { return fn(adapt(tx)) })
		},
		poll: func(fn func(destructionTx, int64, destruction) error) (bool, error) {
			poll, err := runner.HandleTx(func(_ context.Context, tx pgx.Tx, jobID int64, batch destruction) error {
				return fn(adapt(tx), jobID, batch)
			}).Poll(db)
			if err != nil {
				return false, err
			}
			return poll(ctx)
		},
	}
}

func TestPostgresAsyncDestroy(t *testing.T) {
	checkDestruction(t, postgresDestruction(t, testdb.Postgres(t, job.Migrations()), "order.lines"))
}
