package mailer

import (
	"context"
	"fmt"
	"io"

	"github.com/mbriggs/grail/record"
)

// WriteMailbox prints local deliveries in job order. HTML-only messages
// show a marker so the terminal never needs to interpret HTML.
func WriteMailbox(ctx context.Context, db record.DB, out io.Writer) error {
	rows, err := db.Query(ctx, `SELECT recipient,subject,
 CASE WHEN body='' AND html<>'' THEN '[HTML only]' ELSE body END
 FROM grail_jobs.deliveries ORDER BY job_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var recipient, subject, body string
		if err := rows.Scan(&recipient, &subject, &body); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "To: %s\nSubject: %s\n%s\n\n", recipient, subject, body); err != nil {
			return err
		}
	}
	return rows.Err()
}
