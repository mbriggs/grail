package mailbox

import (
	"context"
	"errors"
	"github.com/mbriggs/grail/internal/testcases"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	appdb "github.com/mbriggs/grail/testdb"
)

type receiveCall func(context.Context, []byte) (bool, error)

func TestReceiptParity(t *testing.T) {
	testcases.RunEngines(t, func(t *testing.T) {
		db := database(t)
		worker := testdb.LostPostgresCommit(t, db)
		receiptParity(t, func(ctx context.Context, raw []byte) (bool, error) { return Receive(ctx, worker, raw) },
			func(ctx context.Context, raw []byte) (bool, error) { return Receive(ctx, db, raw) },
			func(receipts, jobs, linked *int) error {
				return db.QueryRow(t.Context(), `SELECT count(DISTINCT r.id),count(j.id),count(DISTINCT r.id) FILTER(WHERE r.id IS NOT NULL AND j.queue=$1)
                FROM grail_mailbox.inbound_emails r FULL JOIN grail_jobs.pending j ON j.payload=to_jsonb(r.id)`, string(route)).Scan(receipts, jobs, linked)
			})
	}, func(t *testing.T) {
		db := sqliteMailbox(t)
		worker := testdb.LostSQLiteCommit(t, db, appdb.SQLitePath(t, db))
		receiptParity(t, func(ctx context.Context, raw []byte) (bool, error) { return ReceiveSQLite(ctx, worker, raw) },
			func(ctx context.Context, raw []byte) (bool, error) { return ReceiveSQLite(ctx, db, raw) },
			func(receipts, jobs, linked *int) error {
				return db.QueryRowContext(t.Context(), `SELECT count(DISTINCT r.id),count(j.id),count(DISTINCT r.id) FILTER(WHERE r.id IS NOT NULL AND j.queue=?)
                FROM grail_mailbox_inbound_emails r FULL JOIN grail_jobs_pending j ON CAST(j.payload AS TEXT)=CAST(r.id AS TEXT)`, string(route)).Scan(receipts, jobs, linked)
			})
	})
}

func receiptParity(t *testing.T, lost, receive receiveCall, counts func(*int, *int, *int) error) {
	t.Helper()
	ctx := t.Context()
	check := func(want int) {
		t.Helper()
		var receipts, jobs, linked int
		if err := counts(&receipts, &jobs, &linked); err != nil || receipts != want || jobs != want || linked != want {
			t.Fatalf("receipts=%d jobs=%d linked=%d want=%d: %v", receipts, jobs, linked, want, err)
		}
	}
	first := []byte("To: ada@example.org\r\n\r\nfirst")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if fresh, err := receive(canceled, first); fresh || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %t, %v", fresh, err)
	}
	check(0)
	if fresh, err := lost(ctx, first); fresh || err == nil {
		t.Fatalf("lost reply reported success: %t, %v", fresh, err)
	}
	check(1)
	if fresh, err := receive(ctx, first); fresh || err != nil {
		t.Fatalf("duplicate: %t, %v", fresh, err)
	}
	check(1)
	type result struct {
		err   error
		fresh bool
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			fresh, err := receive(ctx, []byte("To: ada@example.org\r\n\r\nsecond"))
			results <- result{err, fresh}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.fresh == b.fresh {
		t.Fatalf("duplicate race: %t, %v and %t, %v", a.fresh, a.err, b.fresh, b.err)
	}
	check(2)
}
