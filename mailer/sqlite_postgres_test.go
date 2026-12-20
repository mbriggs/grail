//go:build !grail_sqlite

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
	_ "modernc.org/sqlite"
)

func postgresMailbox(t *testing.T, want []mailer.Message) string {
	ctx := t.Context()
	pg := testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	captureMessages(t, want, func(id int64, m mailer.Message) error {
		return pgx.BeginFunc(ctx, pg, func(tx pgx.Tx) error { return deliveries.Capture(ctx, tx, id, m) })
	})
	reference, err := deliveries.All(ctx, pg)
	if err != nil || !reflect.DeepEqual(want, reference) {
		t.Fatal(reference, err)
	}
	// Refuse conflicting destinations even when a row was written outside Capture.
	if _, err := pg.Exec(ctx, "UPDATE grail_jobs.deliveries SET recipient='extra@example.org' WHERE job_id=2"); err != nil {
		t.Fatal(err)
	}
	if partial, err := deliveries.All(ctx, pg); err == nil || partial != nil {
		t.Fatal(partial, err)
	}
	if _, err := pg.Exec(ctx, "UPDATE grail_jobs.deliveries SET recipient='' WHERE job_id=2"); err != nil {
		t.Fatal(err)
	}
	var pgPreview bytes.Buffer
	if err := deliveries.WriteMailbox(ctx, pg, &pgPreview); err != nil {
		t.Fatal(err)
	}
	if pgPreview.Len() == 0 {
		t.Fatal("empty mailbox")
	}
	return pgPreview.String()
}
