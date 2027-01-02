package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
)

func accountPoll(t *testing.T, db *sql.DB, links MailLinks, sent *[]mailer.Message) job.Poll {
	t.Helper()
	worker := AccountMailer{
		Origin: "https://campfire.example", From: "team@example.org",
		Deliver: func(_ context.Context, m mailer.Message) error { *sent = append(*sent, m); return nil },
	}
	poll, err := worker.Poll(sqlite.Wrap(db), links)
	if err != nil {
		t.Fatal(err)
	}
	return poll
}

func TestAccountMailRecovery(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	invite, err := Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	var sent []mailer.Message
	refuse := false
	worker := AccountMailer{Origin: "https://campfire.example", From: "team@example.org", Deliver: func(_ context.Context, m mailer.Message) error {
		sent = append(sent, m)
		if refuse {
			return job.NotApplied(errors.New("relay is busy"))
		}
		return nil
	}}
	poll, err := worker.Poll(records, links)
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
	// The relay refuses the first message. The next attempt looks everything up again.
	replay := func(enqueue error, change string, subject string) {
		t.Helper()
		if enqueue != nil {
			t.Fatal(enqueue)
		}
		sent, refuse = nil, true
		if ok, err := poll(ctx); !ok || err == nil || !strings.Contains(err.Error(), "relay is busy") || len(sent) != 1 {
			t.Fatalf("first attempt worked=%v delivered=%d err=%v", ok, len(sent), err)
		}
		refuse = false
		if change != "" {
			exec(change)
		}
		exec("UPDATE grail_jobs_pending SET available_at=0")
		jobtest.Work(t, poll)
		jobtest.Idle(t, poll)
		if subject == "" {
			if len(sent) != 1 {
				t.Fatal("delivered stale mail")
			}
		} else if len(sent) != 2 || sent[0].ID == "" || sent[1].ID != sent[0].ID || sent[1].To[0] != sent[0].To[0] || !strings.HasPrefix(sent[1].Subject, subject) {
			t.Fatal("expected redelivery to the same recipient with the same ID and subject prefix", subject)
		}
	}
	replay(RequestReset(ctx, records, "ada@example.org"), "", "Reset your password")
	replay(RequestReset(ctx, records, "ada@example.org"), "UPDATE users SET email_address='other@example.org' WHERE id=1", "")
	replay(RequestVerification(ctx, records, invite.Code, "pat@example.org"), "UPDATE users SET email_address='pat@example.org' WHERE id=2", "You already have an account on ")
	replay(RequestVerification(ctx, records, invite.Code, "new@example.org"), "UPDATE accounts SET verify_email_addresses=0", "")
	exec("UPDATE accounts SET verify_email_addresses=1")
	replay(RequestVerification(ctx, records, invite.Code, "new@example.org"), "UPDATE invitations SET code='rotated'", "")
}

// Mail has left the process, but the worker can't acknowledge the job. It runs again and
// doesn't send again.
func TestAccountMailOnce(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	var sent []mailer.Message
	poll := accountPoll(t, db, links, &sent)
	if resetErr := RequestReset(ctx, records, "ada@example.org"); resetErr != nil {
		t.Fatal(resetErr)
	}
	if _, execErr := db.ExecContext(ctx, `CREATE TRIGGER interrupt BEFORE DELETE ON grail_jobs_pending
 BEGIN SELECT RAISE(ABORT,'lost acknowledgement'); END`); execErr != nil {
		t.Fatal(execErr)
	}
	if ok, pollErr := poll(ctx); !ok || pollErr == nil || len(sent) != 1 {
		t.Fatalf("first attempt worked=%v delivered=%d err=%v", ok, len(sent), pollErr)
	}
	if _, execErr := db.ExecContext(ctx, "DROP TRIGGER interrupt"); execErr != nil {
		t.Fatal(execErr)
	}
	if n := jobtest.ExpireLeases(t, records, resets); n != 1 {
		t.Fatalf("%d abandoned leases, want 1", n)
	}
	jobtest.Work(t, poll)
	jobtest.Idle(t, poll)
	if len(sent) != 1 {
		t.Fatalf("sent %d times", len(sent))
	}
}

func TestVerificationRecipient(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(t.Context(), "UPDATE accounts SET verify_email_addresses=1"); err != nil {
		t.Fatal(err)
	}
	invite, err := Invitations.Sole(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	var sent []mailer.Message
	poll := accountPoll(t, db, links, &sent)
	const domain = "@example.org"
	address := strings.Repeat("a", 980-len(domain)) + domain
	// Lowercasing U+023A expands each letter from two to three bytes.
	for _, raw := range []string{"bad\xff" + domain, strings.Repeat("Ⱥ", 323) + domain, "a" + address} {
		if err := RequestVerification(ctx, records, invite.Code, raw); err == nil {
			t.Fatal("accepted invalid recipient")
		}
	}
	if worked, err := poll(ctx); err != nil || worked {
		t.Fatal("unexpected delivery job", err)
	}
	if err := RequestVerification(ctx, records, invite.Code, " "+strings.ToUpper(address)+" "); err != nil {
		t.Fatal(err)
	}
	if worked, err := poll(ctx); err != nil || !worked || len(sent) != 1 {
		t.Fatal(worked, err, len(sent))
	}
	message := sent[0]
	if len(message.To) != 1 || message.To[0].Address != address {
		t.Fatal("delivery lost normalized recipient")
	}
	if _, err := message.Encode(time.Now()); err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(message.Body, "/join/"+invite.Code+"?verification_token=")
	token, _, _ := strings.Cut(rest, "\n")
	if !ok || links.Address(invite.Code, token) != address {
		t.Fatal("join link lost normalized address")
	}
}

func TestDelayedAccountMail(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
		db, _ := freshPresenceDB(t)
		records := sqlite.Wrap(db)
		ctx := t.Context()
		links, err := NewMailLinks(strings.Repeat("ab", 32))
		if err != nil {
			t.Fatal(err)
		}
		var sent mailer.Message
		worker := AccountMailer{
			Origin: "https://campfire.example", From: "team@example.org",
			Deliver: func(_ context.Context, m mailer.Message) error { sent = m; return nil },
		}
		poll, err := worker.Poll(records, links)
		if err != nil {
			t.Fatal(err)
		}
		check := func(prefix string, lifetime time.Duration, valid func(string) bool) {
			t.Helper()
			time.Sleep(48 * time.Hour)
			if worked, pollErr := poll(ctx); !worked || pollErr != nil {
				t.Fatal(worked, pollErr)
			}
			notice := "This link will work for " + calendar.Decompose(lifetime).String() + "."
			if !strings.Contains(sent.Body, notice) || !strings.Contains(string(sent.HTML), notice) {
				t.Fatal("missing notice", notice)
			}
			_, suffix, ok := strings.Cut(sent.Body, prefix)
			token, _, _ := strings.Cut(suffix, "\n")
			if !ok || token == "" || !strings.Contains(string(sent.HTML), prefix+token) {
				t.Fatal("missing or mismatched link")
			}
			time.Sleep(lifetime - time.Millisecond)
			if !valid(token) {
				t.Fatal("queue delay shortened link lifetime")
			}
			time.Sleep(time.Millisecond)
			if valid(token) {
				t.Fatal("link still valid at expiry")
			}
		}

		if requestResetErr := RequestReset(ctx, records, "ada@example.org"); requestResetErr != nil {
			t.Fatal(requestResetErr)
		}
		check("/session/password_resets/", resetLifetime, func(token string) bool {
			email, resetEmailErr := links.ResetEmail(ctx, records, token)
			return resetEmailErr == nil && email == "ada@example.org"
		})

		if _, execErr := db.ExecContext(ctx, "UPDATE accounts SET verify_email_addresses=1"); execErr != nil {
			t.Fatal(execErr)
		}
		invite, err := Invitations.Find(ctx, records, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := RequestVerification(ctx, records, invite.Code, "new@example.org"); err != nil {
			t.Fatal(err)
		}
		check("?verification_token=", 24*time.Hour, func(token string) bool {
			return links.Address(invite.Code, token) == "new@example.org"
		})
	})
}

// Replay the same address change as testdata/grail_account_mail_test.rb.
func TestAccountMailAddressChange(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	invite, err := Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE accounts SET verify_email_addresses=1"); err != nil {
		t.Fatal(err)
	}
	const old, current = "ada@example.org", "new@example.org"
	for _, raw := range []string{"bad\xff@example.org", strings.Repeat("Ⱥ", 323) + "@example.org", "Ada <ada@example.org>"} {
		if err := RequestVerification(ctx, records, invite.Code, raw); !errors.Is(err, ErrRegistration) {
			t.Fatalf("expected invalid verification recipient, got %v", err)
		}
	}
	if err := RequestReset(ctx, records, old); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{" Ada@example.org ", "NEW@example.org"} {
		if err := RequestVerification(ctx, records, invite.Code, address); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "UPDATE users SET email_address=? WHERE id=1", current); err != nil {
		t.Fatal(err)
	}

	var sent []mailer.Message
	poll := accountPoll(t, db, links, &sent)
	for _, want := range []bool{true, true, true, false} {
		if ok, err := poll(ctx); ok != want || err != nil {
			t.Fatal(ok, err)
		}
	}
	if len(sent) != 2 {
		t.Fatalf("got %d deliveries, want two signup replies and no reset", len(sent))
	}
	want := map[string]string{old: "Finish joining ", current: "You already have an account on "}
	for _, m := range sent {
		if len(m.To) != 1 {
			t.Fatalf("got %d recipients", len(m.To))
		}
		address := m.To[0].Address
		if prefix, ok := want[address]; !ok || !strings.HasPrefix(m.Subject, prefix) {
			t.Fatalf("unexpected mail for %s: %s", address, m.Subject)
		}
		delete(want, address)
	}
}

func TestAccountMailLayout(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	links, err := NewMailLinks(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	var sent []mailer.Message
	poll := accountPoll(t, db, links, &sent)
	invite, err := Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE accounts SET verify_email_addresses=1"); err != nil {
		t.Fatal(err)
	}
	if err := RequestReset(ctx, records, "ada@example.org"); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"ada@example.org", "new@example.org"} {
		if err := RequestVerification(ctx, records, invite.Code, address); err != nil {
			t.Fatal(err)
		}
	}
	// The worker must use branding as of delivery, even for password resets.
	if _, err := db.ExecContext(t.Context(), `UPDATE accounts SET name='Team & Co';
INSERT INTO logos(account_id,version,large,small) VALUES(1,'updated',x'01',x'02')`); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if worked, err := poll(ctx); !worked || err != nil {
			t.Fatal(worked, err)
		}
	}
	if len(sent) != 3 {
		t.Fatal(len(sent))
	}
	for _, m := range sent {
		for _, fragment := range []string{`class="mail-panel"`, `class="mail-button"`, `prefers-color-scheme: dark`, `Team &amp; Co`, `src="https://campfire.example/account/logo?size=small&amp;v=updated"`} {
			if !strings.Contains(string(m.HTML), fragment) || strings.Contains(m.Body, fragment) {
				t.Errorf("%s: expected %q in HTML only", m.Subject, fragment)
			}
		}
	}
}

func TestResetDeliveryChange(t *testing.T) {
	t.Parallel()
	for _, change := range []record.Assignment[User]{Users.EmailAddress.Set("new@example.org"), Users.PasswordDigest.Set("changed")} {
		t.Run(fmt.Sprintf("%s='%v'", change.Name(), change.Value()), func(t *testing.T) {
			ctx := t.Context()
			db, _ := presenceDB(t)
			records := sqlite.Wrap(db)
			links, err := NewMailLinks(strings.Repeat("ab", 32))
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if requestResetErr := RequestReset(ctx, records, "ada@example.org"); requestResetErr != nil {
					t.Fatal(requestResetErr)
				}
			}
			var sent []mailer.Message
			worker := AccountMailer{
				Origin: "https://campfire.example", From: "team@example.org",
				Deliver: func(ctx context.Context, m mailer.Message) error {
					// The first message is in flight when the credentials change.
					sent = append(sent, m)
					_, updateErr := Users.Update(ctx, records, 1, change)
					return updateErr
				},
			}
			poll, err := worker.Poll(records, links)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if worked, err := poll(ctx); !worked || err != nil {
					t.Fatal(worked, err)
				}
			}
			// The second request finds the account again, if the address is still somebody's.
			want := 1
			if change.Name() == Users.PasswordDigest.Name() {
				want = 2
			}
			if len(sent) != want || len(sent[0].To) != 1 || sent[0].To[0].Address != "ada@example.org" {
				t.Fatal("sent", len(sent), "messages")
			}
			_, tail, ok := strings.Cut(sent[0].Body, "/session/password_resets/")
			token, _, _ := strings.Cut(tail, "\n")
			if !ok || token == "" {
				t.Fatal("missing reset link")
			}
			if email, err := links.ResetEmail(ctx, records, strings.TrimSpace(token)); email != "" || !errors.Is(err, signed.ErrInvalid) {
				t.Fatal("in-flight reset link survived credential change", err)
			}
		})
	}
}

func TestAccountMailPreviews(t *testing.T) {
	t.Parallel()
	messages, err := MailPreviews(accountMailFiles, []byte("sample icon"))
	if err != nil || len(messages) != 3 {
		t.Fatal(len(messages), err)
	}
	for action, path := range map[string]string{
		"reset":              "/session/password_resets/preview",
		"existing_account":   "/session/new?email_address=ada%40example.org",
		"email_verification": "/join/demo?verification_token=preview",
	} {
		load, ok := messages[action]
		if !ok {
			t.Fatalf("missing sample %s", action)
		}
		msg, loadErr := load()
		if loadErr != nil || msg.Subject == "" || msg.ID != "preview-"+action+"@campfire.example" {
			t.Fatalf("%s: incomplete preview %q: %v", action, msg.ID, loadErr)
		}
		if _, encodeErr := msg.Encode(time.Now()); encodeErr != nil {
			t.Fatal(encodeErr)
		}
		if len(msg.Attachments) != 1 || !strings.Contains(string(msg.HTML), "cid:"+msg.Attachments[0].ContentID) {
			t.Errorf("%s: missing inline logo", action)
		}
		url := "https://campfire.example" + path
		if !strings.Contains(msg.Body, url) || !strings.Contains(string(msg.HTML), `href="`+url+`"`) || !strings.Contains(string(msg.HTML), `class="mail-panel"`) {
			t.Errorf("%s: missing sample link or layout", action)
		}
	}
}
