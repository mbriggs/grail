package pg_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func postgresDestruction(t *testing.T, db *pgxpool.Pool, name job.Queue[destruction]) destructionRun {
	ctx := t.Context()
	runner := job.Runner[destruction]{Queue: name, Rules: []job.Rule[destruction]{
		{Name: "fault", Match: isLineFault, Wait: job.Fixed(0, 0)},
	}}
	return destructionRunner(ctx, pgdb.Open(db), " FOR UPDATE", runner.Queue.Enqueue, func(fn func(context.Context, record.Tx, int64, destruction) error) (job.Poll, error) {
		return runner.HandleTx(fn).Poll(pgdb.Open(db))
	})
}

func TestPostgresAsyncDestroy(t *testing.T) {
	checkDestruction(t, postgresDestruction(t, testdb.Postgres(t, job.Migrations()), "order.lines"))
}
