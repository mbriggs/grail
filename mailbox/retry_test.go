package mailbox

import (
	"context"
	"errors"
	"net/mail"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func exhausted(t *testing.T, db *pgxpool.Pool) int64 {
	t.Helper()
	ctx := t.Context()
	if fresh, err := Receive(ctx, pg.Wrap(db), []byte("To: user@example.org\r\n\r\nhello")); err != nil || !fresh {
		t.Fatal(fresh, err)
	}
	r := Router{Attempts: 1}
	worked, err := r.ProcessOne(ctx, pg.Wrap(db), func(context.Context, record.Tx, *mail.Message) error { return errors.New("offline") })
	if err != nil || !worked {
		t.Fatal(worked, err)
	}
	var id int64
	if err := db.QueryRow(ctx, "SELECT id FROM grail_mailbox.inbound_emails WHERE status='failed' AND processed_at IS NOT NULL").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRetryRollback(t *testing.T) {
	db := database(t)
	id := exhausted(t, db)
	ctx := t.Context()
	if _, err := db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT reject_retry CHECK(false)"); err != nil {
		t.Fatal(err)
	}
	if ok, err := Retry(ctx, pg.Wrap(db), id); ok || !pg.Constraint(err, pg.CheckViolation, "reject_retry") {
		t.Fatal(ok, err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT reject_retry"); err != nil {
		t.Fatal(err)
	}
	if ok, err := Retry(ctx, pg.Wrap(db), id); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

// Force the second session to find the failed version before waiting for
// the first. PostgreSQL must recheck eligibility once the lock is released.
func TestReceiptRetryContention(t *testing.T) {
	for _, pair := range []string{"retry-retry", "retry-purge", "purge-retry"} {
		for _, end := range []string{"commit", "rollback"} {
			t.Run(pair+"/"+end, func(t *testing.T) {
				t.Parallel()
				db := database(t)
				id := exhausted(t, db)
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				retry := func(db pg.DB) (bool, error) { return Retry(ctx, pg.Wrap(db), id) }
				purge := func(db pg.DB) (bool, error) {
					return record.Transaction(ctx, pg.Wrap(db), func(tx record.Tx) (bool, error) {
						n, err := Purge(ctx, tx, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
						return n == 1, err
					})
				}
				first, second := retry, retry
				if pair == "retry-purge" {
					second = purge
				}
				if pair == "purge-retry" {
					first = purge
				}
				tx, err := db.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer testdb.Rollback(t, tx)
				if ok, firstErr := first(tx); firstErr != nil || !ok {
					t.Fatal(ok, firstErr)
				}
				conn, err := db.Acquire(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Release()
				pid := conn.Conn().PgConn().PID()
				done := make(chan struct{})
				var won bool
				var failure error
				go func() { defer close(done); won, failure = second(conn) }()
				defer func() { cancel(); <-done }()
				testdb.WaitForBlock(t, ctx, tx, pid, done)
				if end == "commit" {
					err = tx.Commit(ctx)
				} else {
					err = tx.Rollback(ctx)
				}
				if err != nil {
					t.Fatal(err)
				}
				<-done
				if failure != nil || won != (end == "rollback") {
					t.Fatal(won, failure)
				}
				want := 1
				if pair == "purge-retry" && !won || pair == "retry-purge" && won {
					want = 0
				}
				var pending, total int
				err = db.QueryRow(ctx, `SELECT count(*), (SELECT count(*) FROM grail_jobs.pending)
 FROM grail_mailbox.inbound_emails WHERE id=$1 AND status='pending' AND processed_at IS NULL`, id).Scan(&pending, &total)
				if err != nil || pending != want || total != want {
					t.Fatal(pending, total, err)
				}
				if ok, retryErr := Retry(ctx, pg.Wrap(db), id); retryErr != nil || ok {
					t.Fatal(ok, retryErr)
				}
				worked, err := (Router{}).ProcessOne(ctx, pg.Wrap(db), func(context.Context, record.Tx, *mail.Message) error { return nil })
				if err != nil || worked != (want == 1) {
					t.Fatal(worked, err)
				}
				if ok, err := Retry(ctx, pg.Wrap(db), id); err != nil || ok {
					t.Fatal(ok, err)
				}
			})
		}
	}
}
