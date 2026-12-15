package outbound

import (
	"context"
	"fmt"
	"io"

	"grail/mailer"
	"grail/record"
)

// WriteMailbox prints the text alternative of each local delivery in job order.
func WriteMailbox(ctx context.Context, db record.DB, out io.Writer) error {
	messages, err := mailer.All(ctx, db)
	if err != nil {
		return err
	}
	for _, m := range messages {
		if _, err := fmt.Fprintf(out, "To: %s\nSubject: %s\n%s\n\n", m.Recipient, m.Subject, m.Body); err != nil {
			return err
		}
	}
	return nil
}
