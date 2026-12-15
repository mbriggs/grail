package mailer_test

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
	"grail/job"
	"grail/mailer"
)

func TestCapture(t *testing.T) {
	db := testdb.Postgres(t, job.Migrations())
	ctx := t.Context()
	letter := mailer.Message{Recipient: "reader@example.org", Subject: "Tea", Body: "Ready"}
	capture := func(tx pgx.Tx) error { return mailer.Capture(ctx, tx, 42, letter) }
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := capture(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := mailer.All(ctx, db); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if err := pgx.BeginFunc(ctx, db, capture); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		retry := letter
		retry.Subject = "Changed after commit"
		return mailer.Capture(ctx, tx, 42, retry)
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := mailer.All(ctx, db); err != nil || len(got) != 1 || got[0] != letter {
		t.Fatal(got, err)
	}
}
