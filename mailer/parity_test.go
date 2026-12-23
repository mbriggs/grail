package mailer_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/mbriggs/grail/internal/sqlitetest"
	"github.com/mbriggs/grail/internal/testcases"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record/sqlite"
	appdb "github.com/mbriggs/grail/testdb"
)

// Use the same job key through a rollback, an unknown outcome and a retry
// with a different payload. Only the first durable message should survive.
func TestCaptureParity(t *testing.T) {
	testcases.RunEngines(t, postgresCapture, func(t *testing.T) {
		db := appdb.SQLite(t, job.SQLiteMigrations(), deliveries.SQLiteMigrations())
		worker := testdb.LostSQLiteCommit(t, db, appdb.SQLitePath(t, db))
		captureParity(t, func(ctx context.Context, m mailer.Message, outcome error) error {
			return sqlitetest.TransactionFunc(ctx, worker, func(tx *sqlite.Tx) error {
				if err := deliveries.Capture(ctx, tx, 42, m); err != nil {
					return err
				}
				return outcome
			})
		}, func() ([]mailer.Message, error) { return deliveries.All(t.Context(), sqlite.Wrap(db)) })
	})
}

func captureParity(t *testing.T, capture func(context.Context, mailer.Message, error) error, all func() ([]mailer.Message, error)) {
	t.Helper()
	ctx := t.Context()
	msg := ticketReply()
	msg.HTML = "<p>Fixed</p>"
	msg.Headers = []mailer.Header{{Name: "X-Ticket", Value: "74"}}
	msg.Attachments = []mailer.Attachment{mailer.Inline("icon.png", "image/png", []byte{0, 255}), {Name: "empty.txt", Type: "text/plain"}}
	invalid := msg
	invalid.Attachments = []mailer.Attachment{{Name: "bad\xff"}}
	if err := capture(ctx, invalid, nil); err == nil {
		t.Fatal("accepted invalid attachment")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := capture(canceled, msg, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	abort := errors.New("worker aborted")
	if err := capture(ctx, msg, abort); !errors.Is(err, abort) {
		t.Fatalf("abort: %v", err)
	}
	if got, err := all(); err != nil || len(got) != 0 {
		t.Fatalf("captured uncommitted messages: %v %v", got, err)
	}
	if err := capture(ctx, msg, nil); err == nil {
		t.Fatal("missing commit error")
	}
	check := func() {
		t.Helper()
		got, err := all()
		if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], msg) {
			t.Fatalf("first durable capture: %+v, %v", got, err)
		}
	}
	check()
	retry := msg
	retry.Body = "after redelivery"
	if err := capture(ctx, retry, nil); err != nil {
		t.Fatal(err)
	}
	check()
}
