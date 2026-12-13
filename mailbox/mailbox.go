// Package mailbox captures messages locally for development and request tests.
package mailbox

import (
	"context"

	"github.com/jackc/pgx/v5"
	"grail/record"
)

type Message struct{ Recipient, Subject, Body string }

func Capture(ctx context.Context, tx pgx.Tx, jobID int64, m Message) error {
	_, err := tx.Exec(ctx, `INSERT INTO grail_jobs.deliveries(job_id,recipient,subject,body)
 VALUES ($1,$2,$3,$4) ON CONFLICT(job_id) DO NOTHING`, jobID, m.Recipient, m.Subject, m.Body)
	return err
}

func All(ctx context.Context, db record.DB) ([]Message, error) {
	rows, err := db.Query(ctx, "SELECT recipient,subject,body FROM grail_jobs.deliveries ORDER BY job_id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Message])
}
