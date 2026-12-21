package mailbox

import (
	"context"
	"errors"
	"net/mail"
	"testing"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestMailboxHandlers(t *testing.T) {
	ctx := t.Context()
	db := database(t)
	if _, err := db.Exec(ctx, ticketSchema+"CREATE TABLE effects(route text,body bytea)"); err != nil {
		t.Fatal(err)
	}
	r := Router{Attempts: 2, Wait: job.Fixed(0, 0)}
	for i, tc := range routeCases {
		h := tc.header
		raw := []byte(h + "\r\n\r\nreply")
		if fresh, err := Receive(ctx, pg.Wrap(db), raw); err != nil || !fresh {
			t.Fatal(fresh, err)
		}
		if i == 0 {
			abort := errors.New("retry")
			worked, err := r.ProcessOne(ctx, pg.Wrap(db), func(ctx context.Context, tx record.Tx, msg *mail.Message) error {
				if err := routeMessage(ctx, tx, msg); err != nil {
					return err
				}
				return abort
			})
			if !worked || !errors.Is(err, abort) {
				t.Fatal(worked, err)
			}
		}
		if worked, err := r.ProcessOne(ctx, pg.Wrap(db), routeMessage); err != nil || !worked {
			t.Fatal(worked, err)
		}
		var got string
		err := db.QueryRow(ctx, `SELECT CASE WHEN status='delivered' THEN
 (SELECT route FROM effects WHERE body='reply' UNION ALL SELECT 'tickets' FROM ticket_parts WHERE data='reply') ELSE status END FROM grail_mailbox.inbound_emails WHERE source=$1`, raw).Scan(&got)
		if err != nil || got != tc.route {
			t.Fatalf("%s got %q: %v", h, got, err)
		}
		if _, err := db.Exec(ctx, "DELETE FROM effects; DELETE FROM ticket_parts; DELETE FROM tickets"); err != nil {
			t.Fatal(err)
		}
	}
}
