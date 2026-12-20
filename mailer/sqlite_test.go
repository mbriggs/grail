package mailer_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"net/mail"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	sqlitejob "github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	appdb "github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestSQLiteCapture(t *testing.T) {
	ctx := t.Context()
	db := appdb.SQLite(t, sqlitejob.Migrations(), deliveries.SQLiteMigrations())
	pg := testdb.Postgres(t, job.Migrations(), deliveries.Migrations())
	rich := ticketReply()
	rich.From.Name, rich.ReplyTo.Address, rich.ReplyTo.Name = "Desk", "reply@example.org", "Help"
	rich.HTML, rich.AutoReply = "<b>private markup</b>", true
	rich.InReplyTo, rich.References = "prior@example.org", []string{"root@example.org", "prior@example.org"}
	rich.Headers = []mailer.Header{{Name: "List-Unsubscribe", Value: "<mailto:leave+private@example.org>"}, {Name: "X-Ref", Value: "private-id"}}
	rich.Attachments = []mailer.Attachment{mailer.Inline("pixel.png", "image/png", []byte{0, 255}), {Name: "private.txt", Type: "text/plain", Data: []byte("private data")}}
	want := []mailer.Message{{To: []mail.Address{{Address: "one@example.org", Name: "First"}}, Subject: "Tea", Body: "Ready"}, rich, {To: []mail.Address{{Address: "two@example.org"}}, Subject: "HTML", HTML: "<p>private</p>"}}
	for i := len(want) - 1; i >= 0; i-- {
		m := want[i]
		if i == 0 {
			m.Attachments = []mailer.Attachment{}
			m.Headers = []mailer.Header{}
		}
		id := int64(i + 1)
		if _, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) { return struct{}{}, deliveries.CaptureSQLite(ctx, tx, id, m) }); err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, pg, func(tx pgx.Tx) error { return deliveries.Capture(ctx, tx, id, m) }); err != nil {
			t.Fatal(err)
		}
	}
	got, err := deliveries.AllSQLite(ctx, db)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	reference, err := deliveries.All(ctx, pg)
	if err != nil || !reflect.DeepEqual(got, reference) {
		t.Fatal(reference, err)
	}
	// Refuse conflicting destinations even when a row was written outside Capture.
	if _, err := pg.Exec(ctx, "UPDATE grail_jobs.deliveries SET recipient='extra@example.org' WHERE job_id=2"); err != nil {
		t.Fatal(err)
	}
	if partial, err := deliveries.All(ctx, pg); err == nil || partial != nil {
		t.Fatal(partial, err)
	}
	if _, err := pg.Exec(ctx, "UPDATE grail_jobs.deliveries SET recipient='' WHERE job_id=2"); err != nil {
		t.Fatal(err)
	}
	var preview, pgPreview bytes.Buffer
	if err := deliveries.WriteMailbox(ctx, pg, &pgPreview); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_deliveries SET attachments='[1]' WHERE job_id=2"); err != nil {
		t.Fatal(err)
	}
	if partial, err := deliveries.AllSQLite(ctx, db); err == nil || partial != nil {
		t.Fatal(partial, err)
	}
	if err := deliveries.WriteMailboxSQLite(ctx, db, &preview); err != nil {
		t.Fatal(err)
	}
	if preview.String() != pgPreview.String() || !strings.Contains(preview.String(), "[HTML only]") || strings.Contains(preview.String(), "private") || strings.Contains(preview.String(), "archive@example.org") {
		t.Fatal(preview.String())
	}
}

func TestSQLiteDeliveryAck(t *testing.T) {
	ctx := t.Context()
	db := appdb.SQLite(t, sqlitejob.Migrations(), deliveries.SQLiteMigrations())
	const q sqlitejob.Queue[string] = "desk"
	if err := q.Submit(ctx, db, "first"); err != nil {
		t.Fatal(err)
	}
	run := func(sql string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	run(`CREATE TRIGGER lose_ack BEFORE DELETE ON grail_jobs_pending
 WHEN EXISTS (SELECT 1 FROM grail_jobs_deliveries WHERE job_id=OLD.id)
 BEGIN SELECT RAISE(ABORT,'ack fault'); END`)
	recipient := "rollback@example.org"
	poll, registerErr := q.HandleTx(func(ctx context.Context, tx *sqlite.Tx, id int64, subject string) error {
		m := mailer.Message{To: []mail.Address{{Address: recipient}}, Subject: subject}
		if err := deliveries.CaptureSQLite(ctx, tx, id, m); err != nil {
			return err
		}
		m.Subject = "duplicate"
		return deliveries.CaptureSQLite(ctx, tx, id, m)
	}).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if _, err := poll(ctx); err == nil || !strings.Contains(err.Error(), "ack fault") {
		t.Fatal(err)
	}
	if got, err := deliveries.AllSQLite(ctx, db); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	run("DROP TRIGGER lose_ack")
	run("UPDATE grail_jobs_pending SET available_at=0")
	recipient = "committed@example.org"
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := q.Submit(ctx, db, "second"); err != nil {
		t.Fatal(err)
	}
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	want := []mailer.Message{{To: []mail.Address{{Address: recipient}}, Subject: "first"}, {To: []mail.Address{{Address: recipient}}, Subject: "second"}}
	if got, err := deliveries.AllSQLite(ctx, db); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
}

func TestSQLiteDeliveryMigration(t *testing.T) {
	ctx := t.Context()
	r := migrate.Runner{SQLitePath: filepath.Join(t.TempDir(), "mail.db"), Sources: []fs.FS{sqlitejob.Migrations(), deliveries.SQLiteMigrations()}}
	if err := r.To(ctx, 13); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", r.SQLitePath)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	const q sqlitejob.Queue[int] = "desk"
	if err := q.Submit(ctx, db, 42); err != nil {
		t.Fatal(err)
	}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	poll, registerErr := q.HandleTx(func(ctx context.Context, tx *sqlite.Tx, id int64, n int) error {
		return deliveries.CaptureSQLite(ctx, tx, id, mailer.Message{To: []mail.Address{{Address: "staff@example.org"}}})
	}).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := r.To(ctx, 13); err == nil {
		t.Fatal("dropped captured mail")
	}
	if err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	m := ticketReply()
	m.Headers = []mailer.Header{{Name: "X-Desk", Value: "support"}}
	if err := sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error { return deliveries.CaptureSQLite(ctx, tx, 2, m) }); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 16); err == nil || !strings.Contains(err.Error(), "empty = 1") {
		t.Fatalf("expected header rollback guard, got %v", err)
	}
	if got, err := deliveries.AllSQLite(ctx, db); err != nil || len(got) != 2 || got[0].Headers != nil || !reflect.DeepEqual(got[1], m) {
		t.Fatal(got, err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM grail_jobs_deliveries"); err != nil {
		t.Fatal(err)
	}
	if err := r.To(ctx, 13); err != nil {
		t.Fatal(err)
	}
}

func TestRailsCaptureWindow(t *testing.T) {
	ctx := t.Context()
	out, err := testcases.Ruby(ctx, append(railsMailerArgs(t), "-e", `
require "action_mailer"
require "action_mailer/test_helper"
require "json"
include ActionMailer::TestHelper
ActionMailer::Base.delivery_method = :test
class DeskMailer < ActionMailer::Base
 def notice(item)
  mail(from: "desk@example.org", to: "staff@example.org", subject: item, body: "Ready")
 end
end
DeskMailer.notice("previous").deliver_now
emails = capture_emails { %w[Tea Tea Coffee].each { |item| DeskMailer.notice(item).deliver_now } }
puts JSON.generate(emails.map { |m| [m.to.first,m.subject,m.body.to_s] })
`)...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var want [][3]string
	if decodeErr := json.Unmarshal(out, &want); decodeErr != nil {
		t.Fatal(decodeErr, string(out))
	}
	db := appdb.SQLite(t, sqlitejob.Migrations(), deliveries.SQLiteMigrations())
	const q sqlitejob.Queue[string] = "desk"
	poll, registerErr := q.HandleTx(func(ctx context.Context, tx *sqlite.Tx, id int64, item string) error {
		return deliveries.CaptureSQLite(ctx, tx, id, mailer.Message{To: []mail.Address{{Address: "staff@example.org"}}, Subject: item, Body: "Ready"})
	}).Poll(db)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	for _, item := range []string{"previous", "Tea", "Tea", "Coffee"} {
		if submitErr := q.Submit(ctx, db, item); submitErr != nil {
			t.Fatal(submitErr)
		}
		if ok, pollErr := poll(ctx); !ok || pollErr != nil {
			t.Fatal(ok, pollErr)
		}
	}
	messages, err := deliveries.AllSQLite(ctx, db)
	if err != nil || len(messages) != 4 {
		t.Fatal(messages, err)
	}
	var got [][3]string
	for _, m := range messages[1:] {
		got = append(got, [3]string{m.To[0].Address, m.Subject, m.Body})
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
}
