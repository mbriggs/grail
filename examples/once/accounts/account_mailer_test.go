package accounts

import (
	"context"
	"strings"
	"testing"

	"github.com/mbriggs/grail/mailer"
)

func TestAccountMailRecovery(t *testing.T) {
	db, _ := presenceDB(t)
	ctx := t.Context()
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	invite, err := Invitations.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	var sent []mailer.Message
	worker := AccountMailer{
		Origin: "https://campfire.example", From: "team@example.org",
		Deliver: func(_ context.Context, m mailer.Message) error { sent = append(sent, m); return nil },
	}
	poll, err := worker.Poll(db, links)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE accounts SET verify_email_addresses=1")
	// Mail has left the process but the worker cannot acknowledge it.
	replay := func(enqueue error, change string, subject string) {
		t.Helper()
		if enqueue != nil {
			t.Fatal(enqueue)
		}
		sent = nil
		exec(`CREATE TRIGGER interrupt BEFORE DELETE ON grail_jobs_pending
 BEGIN SELECT RAISE(ABORT,'lost acknowledgement'); END`)
		if ok, err := poll(ctx); !ok || err == nil || !strings.Contains(err.Error(), "lost acknowledgement") || len(sent) != 1 {
			t.Fatalf("first attempt worked=%v delivered=%d err=%v", ok, len(sent), err)
		}
		exec("DROP TRIGGER interrupt")
		if change != "" {
			exec(change)
		}
		exec("UPDATE grail_jobs_pending SET available_at=0")
		for _, want := range []bool{true, false} {
			if ok, err := poll(ctx); ok != want || err != nil {
				t.Fatal(ok, err)
			}
		}
		if subject == "" {
			if len(sent) != 1 {
				t.Fatal("delivered stale mail")
			}
		} else if len(sent) != 2 || sent[0].ID == "" || sent[1].ID != sent[0].ID || sent[1].To[0] != sent[0].To[0] || !strings.HasPrefix(sent[1].Subject, subject) {
			t.Fatal("expected redelivery to the same recipient with the same ID and subject prefix", subject)
		}
	}
	replay(RequestReset(ctx, db, "ada@example.org"), "", "Reset your password")
	replay(RequestReset(ctx, db, "ada@example.org"), "UPDATE users SET email_address='other@example.org' WHERE id=1", "")
	replay(RequestVerification(ctx, db, invite.Code, "pat@example.org"), "UPDATE users SET email_address='pat@example.org' WHERE id=2", "You already have an account on ")
	replay(RequestVerification(ctx, db, invite.Code, "new@example.org"), "UPDATE accounts SET verify_email_addresses=0", "")
	exec("UPDATE accounts SET verify_email_addresses=1")
	replay(RequestVerification(ctx, db, invite.Code, "new@example.org"), "UPDATE invitations SET code='rotated'", "")
}
