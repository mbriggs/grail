package mailbox_test

import (
	"context"
	"errors"
	"io"
	"net/mail"
	"os"
	"slices"
	"testing"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

// The desk authorized ticket 74 independently of the incoming headers.
// Resolve the current owner when the reply worker runs.
func TestSQLiteTicketThread(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	if _, err := migrate.Copy(dir, "mailbox", mailbox.SQLiteMigrations()); err != nil {
		t.Fatal(err)
	}
	db := testdb.SQLite(t, sqlitejob.Migrations(), deliveries.SQLiteMigrations(), os.DirFS(dir))
	if _, err := db.ExecContext(ctx, `CREATE TABLE tickets(id INTEGER PRIMARY KEY, owner TEXT);
 INSERT INTO tickets VALUES(74,'old@example.org'),(99,'other@example.org');
 CREATE TABLE comments(ticket INTEGER REFERENCES tickets,body BLOB, receipt INTEGER UNIQUE, source BLOB)`); err != nil {
		t.Fatal(err)
	}
	raw := []byte("Reply-To: stranger@example.org\r\nMessage-ID: <incoming@example.org>\r\nReferences: <ticket-99@example.org>\r\n\r\nPlease help")
	if ok, err := mailbox.Receive(ctx, sqlite.Wrap(db), raw); !ok || err != nil {
		t.Fatal(ok, err)
	}
	type reply struct {
		Parent    string
		Ancestors []string
		Ticket    int64
	}
	const replies sqlitejob.Queue[reply] = "desk.reply"
	interrupted := errors.New("interrupted")
	fail := interrupted
	handle := func(ctx context.Context, tx record.Tx, in *mail.Message) error {
		body, err := io.ReadAll(in.Body)
		if err != nil {
			return err
		}
		receipt, ok := mailbox.Current(ctx)
		if !ok {
			t.Fatal("missing receipt")
		}
		if _, execErr := tx.Exec(ctx, "INSERT INTO comments VALUES(74,?,?,?)", body, receipt.ID, receipt.Source()); execErr != nil {
			return execErr
		}
		thread, err := (mailer.Message{}).WithParent(in.Header)
		if err != nil {
			return mailbox.ErrBounce
		}
		if err := replies.Enqueue(ctx, tx, reply{Ticket: 74, Parent: thread.InReplyTo, Ancestors: thread.References}); err != nil {
			return err
		}
		return fail
	}
	router := mailbox.Router{Attempts: 2, Wait: job.Fixed(0, 0)}
	if ok, err := router.ProcessOne(ctx, sqlite.Wrap(db), handle); !ok || !errors.Is(err, interrupted) {
		t.Fatal(ok, err)
	}
	poll, registerErr := replies.HandleTx(func(ctx context.Context, tx record.Tx, id int64, v reply) error {
		m := mailer.Message{Subject: "Ticket update", Body: "Fixed", InReplyTo: v.Parent, References: v.Ancestors}
		var owner string
		if err := record.ScanRow(ctx, tx, "SELECT owner FROM tickets WHERE id=?", []any{v.Ticket}, &owner); err != nil {
			return err
		}
		m.To = []mail.Address{{Address: owner}}
		return deliveries.Capture(ctx, tx, id, m)
	}).Poll(sqlite.Wrap(db))
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(ctx); ok || err != nil {
		t.Fatal("reply survived rollback", ok, err)
	}
	fail = nil
	if ok, err := router.ProcessOne(ctx, sqlite.Wrap(db), handle); !ok || err != nil {
		t.Fatal(ok, err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM comments c JOIN grail_mailbox_inbound_emails r ON c.receipt=r.id
 WHERE ticket=74 AND body=? AND c.source=r.source AND c.source=?`, []byte("Please help"), raw).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE tickets SET owner='owner@example.org' WHERE id=74"); err != nil {
		t.Fatal(err)
	}
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := poll(ctx); ok || err != nil {
		t.Fatal("extra reply", ok, err)
	}
	got, err := deliveries.All(ctx, sqlite.Wrap(db))
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	if m := got[0]; m.To[0].Address != "owner@example.org" || m.InReplyTo != "incoming@example.org" || !slices.Equal(m.References, []string{"ticket-99@example.org", "incoming@example.org"}) {
		t.Fatal(m)
	}
}
