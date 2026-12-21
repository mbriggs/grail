package mailbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

const notices job.Queue[int64] = "desk.rejection"
const question = "Message-ID: <question@example.org>\r\nFrom: stranger@example.org\r\nReply-To: other@example.org\r\nTo: desk@example.org\r\n\r\nQuestion"

type bounceResult struct {
	Status  string
	Replies [][]string
}

// A verified application route has selected ticket 74. Neither the address
// nor any new records from the rejected attempt belong in the job.
func closedTicket(ctx context.Context, tx record.Tx, m *mail.Message) error {
	if _, err := tx.Exec(ctx, "INSERT INTO rejected VALUES(74)"); err != nil {
		return err
	}
	clear(m.Header) // Suppression must use the original input.
	return fmt.Errorf("closed: %w", BounceWith(notices, int64(74)))
}

func deskBounce(t *testing.T) bounceResult {
	t.Helper()
	ctx, db := t.Context(), database(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.Exec(ctx, `CREATE TABLE rejected(id bigint); CREATE TABLE owners(id bigint PRIMARY KEY, email text);
 INSERT INTO owners VALUES(74,'owner@example.org')`)
	check(err)
	process := func(raw []byte) {
		t.Helper()
		fresh, receiveErr := Receive(ctx, pg.Wrap(db), raw)
		check(receiveErr)
		if !fresh {
			t.Fatal("expected new receipt")
		}
		worked, receiveErr := (Router{}).ProcessOne(ctx, pg.Wrap(db), closedTicket)
		check(receiveErr)
		if !worked {
			t.Fatal("missing route")
		}
		if fresh, opErr := Receive(ctx, pg.Wrap(db), raw); opErr != nil || fresh {
			t.Fatal("duplicate receipt", fresh, opErr)
		}
	}
	process([]byte(question))
	var result bounceResult
	check(db.QueryRow(ctx, "SELECT status FROM grail_mailbox.inbound_emails").Scan(&result.Status))
	send := func(ctx context.Context, tx record.Tx, id, ticket int64) error {
		msg := mailer.Message{From: mail.Address{Address: "desk@example.org"}, Subject: "Your email was not delivered", Body: "Ticket closed", AutoReply: true, ID: fmt.Sprintf("rejected-%d@example.org", id)}
		var owner string
		if scanErr := record.ScanRow(ctx, tx, "SELECT email FROM owners WHERE id=$1 FOR SHARE", []any{ticket}, &owner); scanErr != nil {
			return scanErr
		}
		msg.To = []mail.Address{{Address: owner}}
		return deliveries.Capture(ctx, tx, id, msg)
	}
	poll, pollErr := notices.HandleTx(send).Poll(pg.Wrap(db))
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	worked, err := poll(ctx)
	check(err)
	if !worked {
		t.Fatal("missing notification")
	}
	messages, err := deliveries.All(ctx, pg.Wrap(db))
	check(err)
	if len(messages) != 1 || !messages[0].AutoReply {
		t.Fatal(messages)
	}
	m := messages[0]
	result.Replies = append(result.Replies, []string{m.To[0].Address, m.Subject})
	wire, err := m.Encode(time.Unix(0, 0))
	check(err)
	process(wire)
	var effects, pending, bounces int
	check(db.QueryRow(ctx, `SELECT (SELECT count(*) FROM rejected),(SELECT count(*) FROM grail_jobs.pending),
 (SELECT count(*) FROM grail_mailbox.inbound_emails WHERE status='bounced')`).Scan(&effects, &pending, &bounces))
	if effects != 0 || pending != 0 || bounces != 2 {
		t.Fatal(effects, pending, bounces)
	}
	return result
}

func TestBounceReply(t *testing.T) {
	got := deskBounce(t)
	if got.Status != "bounced" || !reflect.DeepEqual(got.Replies, [][]string{{"owner@example.org", "Your email was not delivered"}}) {
		t.Fatal(got)
	}
}

func TestRailsBounce(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), append(railsMailboxArgs(root), "testdata/bounce.rb")...)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+database(t).Config().ConnString())
	cmd.Stdin = bytes.NewBufferString(question)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var ref bounceResult
	if err := json.Unmarshal(out, &ref); err != nil {
		t.Fatal(err, string(out))
	}
	if got := deskBounce(t); !reflect.DeepEqual(got, ref) {
		t.Fatal(got, ref)
	}
}

func TestBounceRecovery(t *testing.T) {
	ctx, db := t.Context(), database(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.Exec(ctx, `CREATE TABLE rejected(id bigint);
 ALTER TABLE grail_jobs.pending ADD CONSTRAINT refuse_reply CHECK (queue <> 'desk.rejection')`)
	check(err)
	_, err = Receive(ctx, pg.Wrap(db), []byte(question))
	check(err)
	r := Router{Attempts: 2, Wait: job.Fixed(0, 0)}
	mixed := errors.New("cleanup failed")
	_, err = r.ProcessOne(ctx, pg.Wrap(db), func(ctx context.Context, tx record.Tx, m *mail.Message) error {
		return errors.Join(closedTicket(ctx, tx, m), mixed)
	})
	if !errors.Is(err, mixed) || !errors.Is(err, ErrBounce) {
		t.Fatal(err)
	}
	_, err = r.ProcessOne(ctx, pg.Wrap(db), closedTicket)
	if !errors.Is(err, ErrBounce) || !pg.Constraint(err, pg.CheckViolation, "refuse_reply") {
		t.Fatal(err)
	}
	assert := func(want string, count int) {
		t.Helper()
		var status string
		var jobs, effects int
		check(db.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM grail_jobs.pending WHERE queue='desk.rejection'),(SELECT count(*) FROM rejected) FROM grail_mailbox.inbound_emails`).Scan(&status, &jobs, &effects))
		if status != want || jobs != count || effects != 0 {
			t.Fatal(status, jobs, effects)
		}
	}
	assert("pending", 0)
	failures, err := route.Failures(ctx, pg.Wrap(db), 0, 2)
	check(err)
	if len(failures) != 1 {
		t.Fatal(failures)
	}
	if fresh, receiveErr := Receive(ctx, pg.Wrap(db), []byte(question)); receiveErr != nil || fresh {
		t.Fatal(fresh, receiveErr)
	}
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT refuse_reply")
	check(err)
	if n, err := route.Retry(ctx, pg.Wrap(db), failures[0].ID); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if worked, err := r.ProcessOne(ctx, pg.Wrap(db), closedTicket); err != nil || !worked {
		t.Fatal(worked, err)
	}
	assert("bounced", 1)
}

func TestBounceMarkers(t *testing.T) {
	for _, queue := range []job.Queue[int64]{"", route} {
		if err := BounceWith(queue, int64(1)); err == nil || errors.Is(err, ErrBounce) {
			t.Fatal("invalid queue accepted", queue)
		}
	}
	for _, tc := range []struct {
		headers  mail.Header
		suppress bool
	}{
		{nil, false},
		{mail.Header{"Auto-Submitted": {"No; owner=desk"}, "Return-Path": {"<sender@example.org>"}}, false},
		{mail.Header{"Auto-Submitted": {"NO", "no"}}, true},
		{mail.Header{"Auto-Submitted": {"auto-generated"}}, true},
		{mail.Header{"Auto-Submitted": {"auto-replied; owner=desk"}}, true},
		{mail.Header{"Auto-Submitted": {""}}, true},
		{mail.Header{"Return-Path": {"<>"}}, true},
		{mail.Header{"Return-Path": {"<sender@example.org>", "<>"}}, true},
		{mail.Header{"Return-Path": {"<> (delivery)"}}, true},
		{mail.Header{"Content-Type": {"Multipart/Report; boundary=abc"}}, true},
		{mail.Header{"Content-Type": {"message/delivery-status"}}, true},
		{mail.Header{"Content-Type": {"message/global-delivery-status"}}, true},
		{mail.Header{"Content-Type": {"message/disposition-notification"}}, true},
		{mail.Header{"Content-Type": {"multipart/alternative; boundary=abc"}}, false},
	} {
		if got := suppressReply(tc.headers); got != tc.suppress {
			t.Errorf("%v: suppress %t", tc.headers, got)
		}
	}
}
