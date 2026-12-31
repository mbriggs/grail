package mailbox

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"net/mail"
	"strconv"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

func TestMailboxReports(t *testing.T) {
	for _, mode := range []string{"bounce", "retry", "panic"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			db := database(t)
			var events []report.Event
			var logs bytes.Buffer
			ctx := report.WithSubscriber(t.Context(), "capture", func(ctx context.Context, e report.Event) {
				if ctx.Err() != nil {
					t.Error(ctx.Err())
				}
				events = append(events, e)
			})
			ctx = report.WithSubscriber(ctx, "log", report.Log(slog.New(slog.NewJSONHandler(&logs, nil)), "receipt_id", "attempt", "job_id", "queue"))
			if ok, err := Receive(ctx, pg.Wrap(db), []byte("To: private@example.org\r\n\r\nraw-secret")); err != nil || !ok {
				t.Fatal(ok, err)
			}
			var id int64
			if err := db.QueryRow(ctx, "SELECT id FROM grail_mailbox.inbound_emails").Scan(&id); err != nil {
				t.Fatal(err)
			}
			router := Router{Attempts: 2, Wait: job.Fixed(0, 0)}
			failure := errors.New("handler-secret")
			handle := func(context.Context, record.Tx, *mail.Message) error {
				switch mode {
				case "bounce":
					return ErrBounce
				case "panic":
					panic("panic-secret")
				}
				return failure
			}
			poll := func(db record.DB) error {
				worked, err := router.ProcessOne(ctx, db, handle)
				if !worked {
					t.Fatal("no work", err)
				}
				return err
			}
			if mode == "bounce" {
				if err := poll(pg.Wrap(db)); err != nil {
					t.Fatal(err)
				}
				if ok, err := Retry(ctx, pg.Wrap(db), id); ok || err != nil || len(events) != 0 {
					t.Fatal(ok, err, len(events))
				}
				return
			}
			if err := poll(pg.Wrap(db)); err == nil || len(events) != 0 {
				t.Fatal(err, len(events))
			}
			rollback := errors.New("rollback")
			for _, end := range []error{rollback, nil} {
				err := pg.Wrap(db).Transaction(ctx, func(tx record.Tx) error {
					if err := poll(tx); err != nil {
						return err
					}
					if len(events) != 0 {
						t.Error("reported before commit")
					}
					return end
				})
				if !errors.Is(err, end) || end != nil && len(events) != 0 {
					t.Fatal(err, len(events))
				}
			}
			if len(events) != 1 {
				t.Fatalf("%d reports after exhaustion", len(events))
			}
			e := events[0]
			if e.Source != "grail.mailbox.route" || e.Handled || e.Fields["receipt_id"] != strconv.FormatInt(id, 10) || e.Fields["attempt"] != "2" || e.Fields["job_id"] == "" || e.Fields["queue"] != string(route) {
				t.Fatal(e.Source, e.Fields)
			}
			if mode == "retry" && !errors.Is(e.Err, failure) || mode == "panic" && !strings.Contains(e.Err.Error(), "panic-secret") {
				t.Fatal("missing handler cause")
			}
			if strings.Contains(logs.String(), "secret") || strings.Contains(logs.String(), "private@") || !strings.Contains(logs.String(), "receipt_id") {
				t.Fatal("unsafe or uncorrelated log")
			}
			if ok, err := Retry(ctx, pg.Wrap(db), id); !ok || err != nil {
				t.Fatal(ok, err)
			}
		})
	}
}

func TestRelayReport(t *testing.T) {
	t.Parallel()
	db := database(t)
	if _, err := db.Exec(t.Context(), "ALTER TABLE grail_mailbox.inbound_emails ADD CONSTRAINT sensitive CHECK(false)"); err != nil {
		t.Fatal(err)
	}
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, e report.Event) { events = append(events, e) })
	relay := Relay{DB: pg.Wrap(db), Password: "private-password", MaxBytes: 256}
	for _, password := range []string{"wrong", relay.Password} {
		req := httptest.NewRequestWithContext(ctx, "POST", "https://example.org/", strings.NewReader("private-source"))
		req.SetBasicAuth("actionmailbox", password)
		req.Header.Set("Content-Type", "message/rfc822")
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, req)
		if password == "wrong" {
			if w.Code != 401 || len(events) != 0 {
				t.Fatal(w.Code, len(events))
			}
		} else if w.Code != 500 || w.Body.Len() != 0 || len(events) != 1 || events[0].Source != "grail.mailbox.relay" || events[0].Handled || !pg.Constraint(events[0].Err, pg.CheckViolation, "sensitive") {
			t.Fatal(w.Code, len(events))
		}
	}
}

func TestUnmanagedAttemptReport(t *testing.T) {
	t.Parallel()
	db := database(t)
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, e report.Event) { events = append(events, e) })
	if ok, err := Receive(ctx, pg.Wrap(db), []byte("To: private@example.org\r\n\r\nbody")); err != nil || !ok {
		t.Fatal(ok, err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.Rollback(t, tx)
	failure := errors.New("offline")
	worked, err := (Router{Attempts: 1}).ProcessOne(ctx, pg.Wrap(tx), func(context.Context, record.Tx, *mail.Message) error { return failure })
	if !worked || err != nil || len(events) != 1 || events[0].Source != "grail.mailbox.attempt" || !errors.Is(events[0].Err, failure) {
		t.Fatalf("worked %v, error %v, events %d", worked, err, len(events))
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := db.QueryRow(ctx, "SELECT status FROM grail_mailbox.inbound_emails").Scan(&status); err != nil || status != "pending" {
		t.Fatal(status, err)
	}
}

// A worker that dies during each attempt leaves no error for a rule. The receipt must not
// wait for a job that has stopped.
func TestAbandonedReceipt(t *testing.T) {
	t.Parallel()
	raw := database(t)
	db, ctx := pg.Wrap(raw), t.Context()
	if ok, err := Receive(ctx, db, []byte("To: a@example.org\r\n\r\nhi")); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := raw.Exec(ctx, "UPDATE grail_jobs.pending SET attempts=99"); err != nil {
		t.Fatal(err)
	}
	worked, err := (Router{}).ProcessOne(ctx, db, func(context.Context, record.Tx, *mail.Message) error { t.Error("ran"); return nil })
	if !worked || err == nil {
		t.Error(worked, err)
	}
	var status string
	if err := raw.QueryRow(ctx, "SELECT status FROM grail_mailbox.inbound_emails").Scan(&status); err != nil || status != "failed" {
		t.Error(status, err)
	}
	var id int64
	if err := raw.QueryRow(ctx, "SELECT id FROM grail_mailbox.inbound_emails").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if ok, err := Retry(ctx, db, id); !ok || err != nil {
		t.Error(ok, err)
	}
	var jobs int
	if err := raw.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending").Scan(&jobs); err != nil || jobs != 1 {
		t.Errorf("%d jobs for one receipt, %v", jobs, err)
	}
}
