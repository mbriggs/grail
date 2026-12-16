package deliveries

import (
	"context"
	"fmt"
	"io"
	"net/mail"
	"strings"

	"github.com/mbriggs/grail/record"
)

// WriteMailbox prints local deliveries in job order. HTML-only messages
// show a marker so the terminal never needs to interpret HTML.
func WriteMailbox(ctx context.Context, db record.DB, out io.Writer) error {
	rows, err := db.Query(ctx, `SELECT recipient,to_addresses,cc_addresses,subject,
 CASE WHEN body='' AND html<>'' THEN '[HTML only]' ELSE body END
 FROM grail_jobs.deliveries ORDER BY job_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var recipient, subject, body string
		var to, cc []mail.Address
		if err := rows.Scan(&recipient, &to, &cc, &subject, &body); err != nil {
			return err
		}
		if err := writePreview(out, recipient, to, cc, subject, body); err != nil {
			return err
		}
	}
	return rows.Err()
}

func addresses(list []mail.Address) string {
	names := make([]string, len(list))
	for i, a := range list {
		names[i] = a.Address
	}
	return strings.Join(names, ", ")
}

func writePreview(out io.Writer, recipient string, to, cc []mail.Address, subject, body string) error {
	if len(to) > 0 {
		recipient = addresses(to)
	}
	if len(cc) > 0 {
		recipient += "\nCc: " + addresses(cc)
	}
	_, err := fmt.Fprintf(out, "To: %s\nSubject: %s\n%s\n\n", recipient, subject, body)
	return err
}
