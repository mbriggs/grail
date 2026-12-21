package mailbox

import (
	"bytes"
	"context"
	"errors"
	"net/mail"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// The desk has already authorized ticket 74. A message claiming to be
// about ticket 99 cannot select that ticket or redirect the reply.
func TestTicketThread(t *testing.T) {
	ctx, db := t.Context(), database(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.Exec(ctx, ticketSchema+`ALTER TABLE tickets ADD COLUMN owner text;
 CREATE TABLE archive(receipt bigint PRIMARY KEY, source bytea);
 INSERT INTO tickets(id,owner) VALUES (74,'old@example.org'),(99,'other@example.org')`)
	check(err)
	raw := []byte("From: unknown@example.org\r\nTo: tickets@example.org\r\nReply-To: stranger@example.org\r\n" +
		"Message-ID: <incoming@example.org>\r\nReferences: <ticket-99@example.org>\r\n <question@example.org>\r\n\r\nPlease help")
	fresh, err := Receive(ctx, pg.Wrap(db), raw)
	check(err)
	if !fresh {
		t.Fatal("expected new receipt")
	}
	type response struct {
		Parent    string
		Ancestors []string
		Ticket    int64
	}
	const replies job.Queue[response] = "desk.reply"
	router := Router{Attempts: 2, Wait: job.Fixed(0, 0)}
	interrupt := errors.New("interrupted")
	fail := interrupt
	handle := func(ctx context.Context, tx record.Tx, in *mail.Message) error {
		receipt, ok := Current(ctx)
		if !ok {
			t.Fatal("missing receipt")
		}
		desk := ticketsMailbox{applicationMailbox{Mail: in, Tx: tx}}
		if storePartsErr := desk.storeParts(ctx, 74); storePartsErr != nil {
			return storePartsErr
		}
		if _, execErr := tx.Exec(ctx, "INSERT INTO archive VALUES($1,$2)", receipt.ID, receipt.Source()); execErr != nil {
			return execErr
		}
		m, withParentErr := (mailer.Message{}).WithParent(in.Header)
		if withParentErr != nil {
			return ErrBounce
		}
		if enqueueErr := replies.Enqueue(ctx, tx, response{Ticket: 74, Parent: m.InReplyTo, Ancestors: m.References}); enqueueErr != nil {
			return enqueueErr
		}
		return fail
	}
	if worked, processOneErr := router.ProcessOne(ctx, pg.Wrap(db), handle); !worked || !errors.Is(processOneErr, interrupt) {
		t.Fatal(worked, processOneErr)
	}
	var n int
	check(db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue=$1", string(replies)).Scan(&n))
	if n != 0 {
		t.Fatal("reply survived rolled back route")
	}
	check(db.QueryRow(ctx, "SELECT count(*) FROM archive").Scan(&n))
	if n != 0 {
		t.Fatal("archive survived rollback")
	}
	fail = nil
	if worked, processOneErr := router.ProcessOne(ctx, pg.Wrap(db), handle); processOneErr != nil || !worked {
		t.Fatal(worked, processOneErr)
	}
	check(db.QueryRow(ctx, "SELECT count(*) FROM ticket_parts WHERE ticket=74 AND data='Please help'").Scan(&n))
	if n != 1 {
		t.Fatal("missing ticket body")
	}
	check(db.QueryRow(ctx, `SELECT count(*) FROM archive a JOIN grail_mailbox.inbound_emails r ON a.receipt=r.id WHERE a.source=r.source AND a.source=$1`, raw).Scan(&n))
	if n != 1 {
		t.Fatal("archive differs from original receipt")
	}
	_, err = db.Exec(ctx, "UPDATE tickets SET owner='owner@example.org' WHERE id=74")
	check(err)
	send := func(ctx context.Context, tx record.Tx, id int64, r response) error {
		msg := mailer.Message{From: mail.Address{Address: "desk@example.org"}, ID: "answer@example.org", Subject: "Ticket update", Body: "Fixed", InReplyTo: r.Parent, References: r.Ancestors}
		var owner string
		if scanErr := record.ScanRow(ctx, tx, "SELECT owner FROM tickets WHERE id=$1 FOR SHARE", []any{r.Ticket}, &owner); scanErr != nil {
			return scanErr
		}
		msg.To = []mail.Address{{Address: owner}}
		return deliveries.Capture(ctx, tx, id, msg)
	}
	poll, pollErr := replies.HandleTx(send).Poll(pg.Wrap(db))
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	if worked, workOneTxErr := poll(ctx); workOneTxErr != nil || !worked {
		t.Fatal(worked, workOneTxErr)
	}
	poll2, pollErr := replies.HandleTx(send).Poll(pg.Wrap(db))
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	if worked, workOneTxErr := poll2(ctx); workOneTxErr != nil || worked {
		t.Fatal("extra reply", worked, workOneTxErr)
	}
	got, err := deliveries.All(ctx, pg.Wrap(db))
	check(err)
	if len(got) != 1 {
		t.Fatal(len(got))
	}
	dest, err := got[0].Destinations()
	check(err)
	if !slices.Equal(dest, []string{"owner@example.org"}) {
		t.Fatal(dest)
	}
	wire, err := got[0].Encode(time.Now())
	check(err)
	msg, err := mail.ReadMessage(bytes.NewReader(wire))
	check(err)
	if msg.Header.Get("To") != "owner@example.org" || msg.Header.Get("Reply-To") != "" || msg.Header.Get("In-Reply-To") != "<incoming@example.org>" || msg.Header.Get("References") != "<ticket-99@example.org> <question@example.org> <incoming@example.org>" {
		t.Fatal(msg.Header)
	}
}
