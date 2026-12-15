package mailer

import (
	"context"
	"fmt"
	"io"

	"github.com/mbriggs/grail/record"
)

// WriteMailbox prints the text alternative of each local delivery in job order.
func WriteMailbox(ctx context.Context, db record.DB, out io.Writer) error {
	rows, err := db.Query(ctx, "SELECT recipient,subject,body FROM grail_jobs.deliveries ORDER BY job_id")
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
