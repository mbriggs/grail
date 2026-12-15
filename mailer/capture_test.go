package mailer_test

import (
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/migrate"
)

func TestCapture(t *testing.T) {
	db := testdb.Postgres(t, job.Migrations())
	ctx := t.Context()
	letter := mailer.Message{Recipient: "reader@example.org", Subject: "Tea", Body: "Ready"}
	capture := func(tx pgx.Tx) error { return mailer.Capture(ctx, tx, 42, letter) }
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
	if got, err := mailer.All(ctx, db); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if err := pgx.BeginFunc(ctx, db, capture); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		retry := letter
		retry.Subject = "Changed after commit"
		return mailer.Capture(ctx, tx, 42, retry)
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := mailer.All(ctx, db); err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], letter) {
		t.Fatal(got, err)
	}
}

func TestCaptureUpgrade(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t)
	r := migrate.Runner{URL: db.Config().ConnString(), Environment: "test", Sources: []fs.FS{job.Migrations()}}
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
	plain := mailer.Message{Recipient: "old@example.org", Subject: "Tea", Body: "Ready"}
	rich := mailer.Message{Recipient: "ada@example.org", RecipientName: "Ada", Subject: "Café", Body: "3 < 4", HTML: "<p>3 &lt; 4</p>", From: "tea@example.org", FromName: "Tea Co", ReplyTo: "shop@example.org", ReplyToName: "Shop", ID: "a@example.org", Attachments: []mailer.Attachment{
		{Name: "茶.bin", Type: "application/octet-stream", Data: []byte{0, 255, 0}},
		{Name: "empty.txt", Type: "text/plain; charset=utf-8", Data: []byte{}},
	}}
	capture := func(id int64, msg mailer.Message) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return mailer.Capture(ctx, tx, id, msg) })
	}
	empty := plain
	empty.Attachments = []mailer.Attachment{}
	check(capture(3, empty))
	check(r.Rollback(ctx, 1))
	check(r.Migrate(ctx))
	if err := capture(1, mailer.Message{Attachments: []mailer.Attachment{{Name: "bad\xff"}}}); err == nil {
		t.Fatal("lossy attachment name")
	}
	check(capture(1, rich))
	check(capture(1, plain))
	if err := r.Rollback(ctx, 1); err == nil || !strings.Contains(err.Error(), "rich deliveries") {
		t.Fatal(err)
	}
	got, err := mailer.All(ctx, db)
	check(err)
	if !reflect.DeepEqual(got, []mailer.Message{rich, plain, plain}) {
		t.Fatalf("unexpected deliveries: %#v", got)
	}
}

func TestInlineCapture(t *testing.T) {
	db := testdb.Postgres(t, job.Migrations())
	ctx := t.Context()
	image := mailer.Inline("badge.png", "image/png", []byte{0, 255})
	file := mailer.Attachment{Name: "badge.png", Type: "application/octet-stream", Data: []byte("original")}
	m := mailer.Message{Recipient: "reader@example.org", Body: "Tea", Subject: "Tea", HTML: "<p>Tea</p>", Attachments: []mailer.Attachment{file, image}}
	capture := func(msg mailer.Message) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return mailer.Capture(ctx, tx, 1, msg) })
	}
	for _, bad := range []mailer.Message{
		{Attachments: []mailer.Attachment{image}},
		{HTML: m.HTML, Attachments: []mailer.Attachment{image, image}},
		{HTML: m.HTML, Attachments: []mailer.Attachment{{ContentID: "bad"}}},
	} {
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
	got, err := mailer.All(ctx, db)
	if err != nil || !reflect.DeepEqual(got, []mailer.Message{m}) {
		t.Fatal(got, err)
	}
}
