//go:build !grail_sqlite

package mailer_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
)

func postgresCapture(t *testing.T) {
	db := testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	worker := testdb.LostPostgresCommit(t, db)
	captureParity(t, func(ctx context.Context, m mailer.Message, outcome error) error {
		return record.TransactionFunc(ctx, worker, func(tx pgx.Tx) error {
			if err := deliveries.Capture(ctx, tx, 42, m); err != nil {
				return err
			}
			return outcome
		})
	}, func() ([]mailer.Message, error) { return deliveries.All(t.Context(), db) })
}
