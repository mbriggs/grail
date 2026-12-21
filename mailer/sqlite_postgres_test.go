package mailer_test

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record/pg"
	_ "modernc.org/sqlite"
)

func postgresMailbox(t *testing.T, want []mailer.Message) string {
	ctx := t.Context()
	pool := testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	captureMessages(t, want, func(id int64, m mailer.Message) error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), id, m) })
	})
	reference, err := deliveries.All(ctx, pg.Wrap(pool))
	if err != nil || !reflect.DeepEqual(want, reference) {
		t.Fatal(reference, err)
	}
	// Refuse conflicting destinations even when a row was written outside Capture.
	if _, err := pool.Exec(ctx, "UPDATE grail_jobs.deliveries SET recipient='extra@example.org' WHERE job_id=2"); err != nil {
		t.Fatal(err)
	}
	if partial, err := deliveries.All(ctx, pg.Wrap(pool)); err == nil || partial != nil {
		t.Fatal(partial, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE grail_jobs.deliveries SET recipient='' WHERE job_id=2"); err != nil {
		t.Fatal(err)
	}
	var pgPreview bytes.Buffer
	if err := deliveries.WriteMailbox(ctx, pg.Wrap(pool), &pgPreview); err != nil {
		t.Fatal(err)
	}
	if pgPreview.Len() == 0 {
		t.Fatal("empty mailbox")
	}
	return pgPreview.String()
}
