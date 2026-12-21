package mailbox

import (
	"context"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func postgresReceipt(t *testing.T) {
	db := database(t)
	worker := testdb.LostPostgresCommit(t, db)
	receiptParity(t, func(ctx context.Context, raw []byte) (bool, error) { return Receive(ctx, pg.Wrap(worker), raw) },
		func(ctx context.Context, raw []byte) (bool, error) { return Receive(ctx, pg.Wrap(db), raw) },
		func(receipts, jobs, linked *int) error {
			return db.QueryRow(t.Context(), `SELECT count(DISTINCT r.id),count(j.id),count(DISTINCT r.id) FILTER(WHERE r.id IS NOT NULL AND j.queue=$1)
                FROM grail_mailbox.inbound_emails r FULL JOIN grail_jobs.pending j ON j.payload=to_jsonb(r.id)`, string(route)).Scan(receipts, jobs, linked)
		})
}
