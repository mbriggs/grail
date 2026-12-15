package main

import (
	"context"
	"errors"
	"net/mail"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailbox"
)

func TestReplyMaintenance(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	for _, bad := range []string{"-1", "0", "30d", "1.5", "65536", " "} {
		if poll, err := replyMaintenance(db, bad, time.Now); err == nil || poll != nil {
			t.Fatal(bad)
		}
	}
	// The worker's clock is deliberately years ahead of the database.
	now := time.Date(2150, 1, 1, 0, 0, 0, 0, time.UTC)
	poll, err := replyMaintenance(db, "30", func() time.Time { return now })
	check(t, err)
	run := func(after time.Duration, work, fail bool) {
		t.Helper()
		now = now.Add(after)
		got, err := poll(ctx)
		if got != work || (err != nil) != fail {
			t.Fatal(now, got, err)
		}
	}
	exec := func(sql string) {
		t.Helper()
		_, err := db.Exec(ctx, sql)
		check(t, err)
	}
	count := func(want int) {
		t.Helper()
		var n int
		check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_mailbox.inbound_emails").Scan(&n))
		if n != want {
			t.Fatalf("receipts %d, want %d", n, want)
		}
	}
	// Keep one failed receipt for operator recovery. Requeue clears the
	// old processing time and successful delivery starts a fresh window.
	raw := []byte("To: stock@example.org\r\n\r\ncheck")
	fresh, err := mailbox.Receive(ctx, db, raw)
	check(t, err)
	if !fresh {
		t.Fatal("missing receipt")
	}
	router := mailbox.Router{Attempts: 1}
	worked, err := router.ProcessOne(ctx, db, func(context.Context, pgx.Tx, *mail.Message) error { return errors.New("offline") })
	check(t, err)
	if !worked {
		t.Fatal("no failure")
	}
	var id int64
	check(t, db.QueryRow(ctx, "UPDATE grail_mailbox.inbound_emails SET processed_at=now()-interval '31 days' WHERE status='failed' RETURNING id").Scan(&id))
	retried, err := mailbox.Retry(ctx, db, id)
	check(t, err)
	if !retried {
		t.Fatal("retry failed")
	}
	run(0, false, false)
	count(1)
	worked, err = router.ProcessOne(ctx, db, func(context.Context, pgx.Tx, *mail.Message) error { return nil })
	check(t, err)
	if !worked {
		t.Fatal("missing retry")
	}
	exec(`INSERT INTO grail_mailbox.inbound_emails(digest,source,status,processed_at)
 SELECT s::bytea,s::bytea,s,clock_timestamp()-interval '31 days'
 FROM unnest(ARRAY['failed','delivered','bounced']) AS s`)
	run(time.Hour-time.Nanosecond, false, false)
	count(4)
	exec(`CREATE FUNCTION reject_purge() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'purge disabled'; END $$;
 CREATE TRIGGER stop_purge BEFORE DELETE ON grail_mailbox.inbound_emails
 FOR EACH ROW EXECUTE FUNCTION reject_purge()`)
	run(time.Nanosecond, false, true)
	count(4)
	exec("DROP TRIGGER stop_purge ON grail_mailbox.inbound_emails")
	run(time.Minute-time.Nanosecond, false, false)
	count(4)
	run(time.Nanosecond, true, false)
	count(1)
	if fresh, err := mailbox.Receive(ctx, db, raw); err != nil || fresh {
		t.Fatal("lost retry receipt", fresh, err)
	}
}

type sweepQueries struct{ calls int }

func (q *sweepQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.calls++
	return ctx
}

func (*sweepQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// The delivery queue gets a turn between maintenance pages, even on a
// one-shot drain after a long outage.
func TestReplyBacklog(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	_, err := db.Exec(ctx, `INSERT INTO grail_mailbox.inbound_emails(digest,source,status,processed_at)
 SELECT n::text::bytea,'receipt','delivered',now()-interval '31 days'
 FROM generate_series(1,20001) n`)
	check(t, err)
	// Only the serial cleanup connection contributes to the count.
	var queries sweepQueries
	cfg := db.Config()
	cfg.Tracer = &queries
	cleanup, err := pgx.ConnectConfig(ctx, cfg)
	check(t, err)
	defer cleanup.Close(context.Background())
	start := func() job.Poll {
		poll, err := replyMaintenance(cleanup, "30", time.Now)
		check(t, err)
		return poll
	}
	count := func() int {
		var n int
		check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_mailbox.inbound_emails").Scan(&n))
		return n
	}
	first := start()
	worked, err := first(ctx)
	check(t, err)
	if n := count(); !worked || n != 19501 {
		t.Fatalf("after one poll, %d receipts remain, want 19501", n)
	}
	// Restart with no in-memory progress. Put a real inbound job behind
	// the first page and route it before the last page.
	fresh, err := mailbox.Receive(ctx, db, []byte("To: stock@example.org\r\n\r\nstop"))
	check(t, err)
	if !fresh {
		t.Fatal("missing receipt")
	}
	routed := false
	delivery := func(ctx context.Context) (bool, error) {
		return (mailbox.Router{}).ProcessOne(ctx, db, func(context.Context, pgx.Tx, *mail.Message) error {
			if n := count(); n != 19002 {
				t.Fatalf("delivery saw %d receipts, want 19001 expired and one processing", n)
			}
			routed = true
			return nil
		})
	}
	check(t, (job.Worker{Queues: []job.Poll{start(), delivery}}).Drain(ctx))
	if !routed || count() != 1 {
		t.Fatal("failed to drain backlog")
	}
	// Two database clock reads across the restart, 40 full deletes and a
	// single short page. The trailing idle turn must issue no statement.
	if queries.calls != 43 {
		t.Fatalf("cleanup executed %d statements, want 43", queries.calls)
	}
}
