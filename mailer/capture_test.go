package mailer_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"mime"
	"net/mail"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestCapture(t *testing.T) {
	db := testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	ctx := t.Context()
	letter := mailer.Message{To: []mail.Address{{Address: "reader@example.org"}}, Subject: "Tea", Body: "Ready"}
	capture := func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), 42, letter) }
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := capture(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := deliveries.All(ctx, pg.Wrap(db)); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if err := pgx.BeginFunc(ctx, db, capture); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		retry := letter
		retry.Subject = "Changed after commit"
		return deliveries.Capture(ctx, pg.WrapTx(tx), 42, retry)
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := deliveries.All(ctx, pg.Wrap(db)); err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], letter) {
		t.Fatal(got, err)
	}
}

func TestCaptureUpgrade(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t)
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{job.Migrations(), deliveries.Migrations()}}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(r.To(ctx, 1))
	_, err := db.Exec(ctx, "INSERT INTO grail_jobs.deliveries(job_id,recipient,subject,body) VALUES(2,'old@example.org','Tea','Ready')")
	check(err)
	check(r.Migrate(ctx))
	plain := mailer.Message{To: []mail.Address{{Address: "old@example.org"}}, Subject: "Tea", Body: "Ready"}
	rich := mailer.Message{To: []mail.Address{{Address: "ada@example.org", Name: "Ada"}}, Subject: "Café", Body: "3 < 4", HTML: "<p>3 &lt; 4</p>", From: mail.Address{Address: "tea@example.org", Name: "Tea Co"}, ReplyTo: mail.Address{Address: "shop@example.org", Name: "Shop"}, ID: "a@example.org", Attachments: []mailer.Attachment{
		{Name: "茶.bin", Type: "application/octet-stream", Data: []byte{0, 255, 0}},
		{Name: "empty.txt", Type: "text/plain; charset=utf-8", Data: []byte{}},
	}}
	capture := func(id int64, msg mailer.Message) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), id, msg) })
	}
	empty := plain
	empty.Attachments = []mailer.Attachment{}
	check(capture(3, empty))
	check(r.To(ctx, 2))
	check(r.Migrate(ctx))
	if captureErr := capture(1, mailer.Message{To: plain.To, Attachments: []mailer.Attachment{{Name: "bad\xff"}}}); captureErr == nil {
		t.Fatal("lossy attachment name")
	}
	check(capture(1, rich))
	check(capture(1, plain))
	check(r.To(ctx, 2))
	if rollbackErr := r.Rollback(ctx, 1); rollbackErr == nil || !strings.Contains(rollbackErr.Error(), "rich deliveries") {
		t.Fatal(rollbackErr)
	}
	check(r.Migrate(ctx))
	got, err := deliveries.All(ctx, pg.Wrap(db))
	check(err)
	if !reflect.DeepEqual(got, []mailer.Message{rich, plain, plain}) {
		t.Fatalf("unexpected deliveries: %#v", got)
	}
}

func TestInlineCapture(t *testing.T) {
	db := testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	ctx := t.Context()
	image := mailer.Inline("badge.png", "image/png", []byte{0, 255})
	file := mailer.Attachment{Name: "badge.png", Type: "application/octet-stream", Data: []byte("original")}
	m := mailer.Message{To: []mail.Address{{Address: "reader@example.org"}}, Body: "Tea", Subject: "Tea", HTML: "<p>Tea</p>", Attachments: []mailer.Attachment{file, image}}
	capture := func(msg mailer.Message) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), 1, msg) })
	}
	for _, bad := range []mailer.Message{
		{Attachments: []mailer.Attachment{image}},
		{HTML: m.HTML, Attachments: []mailer.Attachment{image, image}},
		{HTML: m.HTML, Attachments: []mailer.Attachment{{ContentID: "bad"}}},
	} {
		bad.To = m.To
		if err := capture(bad); err == nil {
			t.Fatal("accepted invalid inline message")
		}
	}
	if err := capture(m); err != nil {
		t.Fatal(err)
	}
	retry := m
	retry.Attachments = []mailer.Attachment{mailer.Inline("badge.png", "image/png", nil)}
	if err := capture(retry); err != nil {
		t.Fatal(err)
	}
	got, err := deliveries.All(ctx, pg.Wrap(db))
	if err != nil || !reflect.DeepEqual(got, []mailer.Message{m}) {
		t.Fatal(got, err)
	}
}

func TestSingleFormatCapture(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	var want []mailer.Message
	for i, name := range []string{"user_mailer/welcome.text.grail", "user_mailer/welcome.html.grail"} {
		v, err := mailer.LoadViews[greeting, string](greetingFiles(""), name)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := v.Render(greeting{}, "Tea & cake", mailer.Message{To: []mail.Address{{Address: "ada@example.org"}}, From: mail.Address{Address: "shop@example.org"}, ID: "welcome@example.org", Subject: "Welcome"})
		if err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), int64(i+1), msg) }); err != nil {
			t.Fatal(err)
		}
		want = append(want, msg)
	}
	got, err := deliveries.All(ctx, pg.Wrap(db))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	var mailbox bytes.Buffer
	if err := deliveries.WriteMailbox(ctx, pg.Wrap(db), &mailbox); err != nil {
		t.Fatal(err)
	}
	if want := "To: ada@example.org\nSubject: Welcome\n[Tea & cake]\n\nTo: ada@example.org\nSubject: Welcome\n[HTML only]\n\n"; mailbox.String() != want {
		t.Fatal(mailbox.String())
	}
	for i, m := range got {
		wire, err := m.Encode(time.Unix(0, 0))
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		media, _, err := mime.ParseMediaType(decoded.Header.Get("Content-Type"))
		if err != nil || media != []string{"text/plain", "text/html"}[i] {
			t.Fatal(media, err)
		}
	}
}

// The worker resolves watchers on each attempt. The first attempt rolls
// back, one watcher loses access, then a duplicate acknowledgement arrives.
func TestTicketReply(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	const q job.Queue[int64] = "tickets.reply"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 74) }))
	var jobID int64
	fail := errors.New("interrupt after capture")
	reply := ticketReply()
	send := func(ctx context.Context, tx record.Tx, id, ticket int64) error {
		if ticket != 74 || (jobID != 0 && jobID != id) {
			t.Errorf("job %d ticket %d", id, ticket)
		}
		jobID = id
		if err := deliveries.Capture(ctx, tx, id, reply); err != nil {
			return err
		}
		return fail
	}
	poll, pollErr := q.HandleTx(send).Poll(pg.Wrap(db))
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	if _, err := poll(ctx); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	got, err := deliveries.All(ctx, pg.Wrap(db))
	check(err)
	if len(got) != 0 {
		t.Fatal("rolled back capture survived")
	}
	reply.Bcc = reply.Bcc[:1]
	fail = nil
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE id=$1", jobID)
	check(err)
	poll2, pollErr := q.HandleTx(send).Poll(pg.Wrap(db))
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	worked, err := poll2(ctx)
	check(err)
	if !worked {
		t.Fatal("missing retry")
	}
	check(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), jobID, ticketReply()) }))
	got, err = deliveries.All(ctx, pg.Wrap(db))
	check(err)
	if !reflect.DeepEqual(got, []mailer.Message{reply}) {
		t.Fatal("committed recipient lists changed")
	}
	checkRecipients(t, got[0], []string{"owner@example.org", "jo@example.org", "team@example.org", "help@example.org", "archive@example.org"})
	var out bytes.Buffer
	check(deliveries.WriteMailbox(ctx, pg.Wrap(db), &out))
	if out.String() != "To: owner@example.org, jo@example.org\nCc: team@example.org, help@example.org\nSubject: Re: ticket 74\nFixed\n\n" {
		t.Fatal(out.String())
	}
}

func TestRecipientMigration(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{job.Migrations(), deliveries.Migrations()}}
	store := func(id int64, m mailer.Message) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), id, m) })
	}
	single := mailer.Message{To: []mail.Address{{Name: "Reader", Address: "reader@example.org"}}, Bcc: []mail.Address{}}
	if err := store(1, single); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	bad := ticketReply()
	bad.Bcc[0].Name = "\xff"
	if err := store(2, bad); err == nil {
		t.Fatal("accepted invalid blind display name")
	}
	blind := ticketReply()
	blind.To, blind.Cc = nil, nil
	if err := store(2, blind); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 2); err == nil || !strings.Contains(err.Error(), "recipient lists") {
		t.Fatal(err)
	}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := deliveries.All(ctx, pg.Wrap(db))
	if err != nil || len(got) != 2 || !reflect.DeepEqual(got[0].To, single.To) || !reflect.DeepEqual(got[1], blind) {
		t.Fatal("lost private envelope", err)
	}
}

func TestThreadMigration(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{job.Migrations(), deliveries.Migrations()}}
	store := func(id int64, m mailer.Message) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), id, m) })
	}
	plain := ticketReply()
	plain.References = []string{}
	if err := store(1, plain); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	reply := ticketReply()
	reply.InReplyTo = "bad\r\nCc: other@example.org"
	if err := store(2, reply); err == nil {
		t.Fatal("invalid parent")
	}
	reply.InReplyTo = "parent@example.org"
	reply.References = []string{"first@example.org", reply.InReplyTo}
	if err := store(2, reply); err != nil {
		t.Fatal(err)
	}
	if err := store(2, plain); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 3); err == nil || !strings.Contains(err.Error(), "threaded deliveries") {
		t.Fatal(err)
	}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := deliveries.All(ctx, pg.Wrap(db))
	if err != nil || !reflect.DeepEqual(got, []mailer.Message{ticketReply(), reply}) {
		t.Fatal(err, got)
	}
}

func TestDeliveryHeaderMigration(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{job.Migrations(), deliveries.Migrations()}}
	m := ticketReply()
	m.Headers = []mailer.Header{}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), 1, m) }); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	m.Headers = []mailer.Header{{Name: "X-Desk", Value: "support"}}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), 2, m) }); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 7); err == nil || !strings.Contains(err.Error(), "custom headers") {
		t.Fatal(err)
	}
	got, err := deliveries.All(ctx, pg.Wrap(db))
	if err != nil || len(got) != 2 || !reflect.DeepEqual(got[0], ticketReply()) || !reflect.DeepEqual(got[1], m) {
		t.Fatal(err, got)
	}
}

func TestAutoReplyMigration(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	r := migrate.Runner{Connect: migratepg.Connect, URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{job.Migrations(), deliveries.Migrations()}}
	if err := r.To(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO grail_jobs.deliveries(job_id,recipient,subject,body) VALUES(1,'old@example.org','Tea','Ready')"); err != nil {
		t.Fatal(err)
	}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	m := ticketReply()
	m.AutoReply = true
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return deliveries.Capture(ctx, pg.WrapTx(tx), 2, m) }); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 4); err == nil || !strings.Contains(err.Error(), "automatic replies") {
		t.Fatal(err)
	}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := deliveries.All(ctx, pg.Wrap(db))
	if err != nil || len(got) != 2 || got[0].AutoReply || !reflect.DeepEqual(got[1], m) {
		t.Fatal(err, got)
	}
}
