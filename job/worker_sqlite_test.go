package job

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestLostFailure(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"park", "retry", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			db, other := openQueue(t)
			var events []report.Event
			ctx := report.WithSubscriber(t.Context(), "queue", func(_ context.Context, e report.Event) { events = append(events, e) })
			if err := enqueue(ctx, db, "q", []byte("tea")); err != nil {
				t.Fatal(err)
			}
			var replacement sqliteLease
			failure := errors.New("offline")
			r := sqliteClaimRunner{Queue: "q"}
			switch mode {
			case "park":
				r.Policy.Attempts = 1
			case "invalid":
				failure = jobrun.ErrInvalidPayload
			}
			worked, err := r.handle(func(ctx context.Context, _ int64, _ []byte) error {
				expireContext(t, ctx, other)
				var err error
				replacement, err = takeLease(ctx, other, "q")
				if err != nil {
					t.Fatal(err)
				}
				return failure
			}).poll(ctx, db)
			if !worked || !errors.Is(err, ErrClaimLost) || !errors.Is(err, failure) {
				t.Fatal(worked, err)
			}
			if attempt := jobrun.Attempt(err); attempt == nil || attempt.Recorded {
				t.Fatal("stale failure counted as progress", err)
			}
			if len(events) != 1 || events[0].Source != "grail.job" || !errors.Is(events[0].Err, ErrClaimLost) {
				t.Fatal("expected one lost claim report", len(events))
			}
			if err := replacement.complete(ctx, other); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBusyAcknowledgement(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx := context.WithValue(t.Context(), limitsKey{}, limits{save: time.Second})
	if err := enqueue(ctx, db, "q", []byte("tea")); err != nil {
		t.Fatal(err)
	}
	r := sqliteClaimRunner{Queue: "q", Policy: jobrun.Policy{Attempts: 1}}
	var lock *sql.Tx
	calls := 0
	// The second connection must hold its lock past the handler's return
	// until the test has observed both busy acknowledgements.
	handle := func(context.Context, int64, []byte) error {
		calls++
		var err error
		lock, err = other.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return nil
	}
	for _, want := range []bool{true, false} {
		worked, err := r.handle(handle).poll(ctx, db)
		if busy, ok := errors.AsType[*driver.Error](err); !ok || busy.Code() != sqlite3.SQLITE_BUSY || worked != want {
			t.Fatal(worked, err)
		}
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	expireContext(t, ctx, other)
	worked, err := r.handle(handle).poll(ctx, db)
	if !worked || !errors.Is(err, jobrun.ErrClaimExpired) || calls != 1 {
		t.Fatal(worked, err, calls)
	}
	if worked, err := r.handle(handle).poll(ctx, db); worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestRenewalCancelsStaleHandler(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := enqueue(ctx, db, "q", []byte("tea")); err != nil {
		t.Fatal(err)
	}
	c, err := takeLease(ctx, db, "q")
	if err != nil {
		t.Fatal(err)
	}
	expireContext(t, ctx, other)
	next, err := takeLease(ctx, other, "q")
	if err != nil {
		t.Fatal(err)
	}
	// Put the first tick due without sleeping through a lease interval.
	r := sqliteClaimRunner{Policy: jobrun.Policy{Attempts: 2}}
	err = r.execute(ctx, db, c, time.Now().Add(-jobrun.Lease/3), func(work context.Context, _ int64, _ []byte) error {
		<-work.Done()
		return work.Err()
	})
	if !errors.Is(err, ErrClaimLost) || !errors.Is(err, context.Canceled) || ctx.Err() != nil {
		t.Fatal(err, ctx.Err())
	}
	if err := next.complete(ctx, other); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkDelivery(b *testing.B) {
	for _, mode := range []string{"storage", "runner"} {
		b.Run(mode, func(b *testing.B) {
			db, _ := openQueue(b)
			ctx := b.Context()
			r := sqliteClaimRunner{Queue: "labels"}
			payload := []byte(`{"product_id":7,"count":9,"revision":2}`)
			b.ReportAllocs()
			for b.Loop() {
				if err := enqueue(ctx, db, r.Queue, payload); err != nil {
					b.Fatal(err)
				}
				if mode == "storage" {
					c, err := takeLease(ctx, db, r.Queue)
					if err != nil {
						b.Fatal(err)
					}
					if err := c.complete(ctx, db); err != nil {
						b.Fatal(err)
					}
				} else if ok, err := r.handle(func(context.Context, int64, []byte) error { return nil }).poll(ctx, db); !ok || err != nil {
					b.Fatal(ok, err)
				}
			}
		})
	}
}

func TestTransactionRechecksClaim(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	if err := enqueue(ctx, db, "labels", []byte("1")); err != nil {
		t.Fatal(err)
	}
	old, err := takeLease(ctx, db, "labels")
	if err != nil {
		t.Fatal(err)
	}
	expireContext(t, ctx, other)
	next, err := takeLease(ctx, other, "labels")
	if err != nil {
		t.Fatal(err)
	}
	r := sqliteClaimRunner{Queue: "labels", Policy: jobrun.Policy{Attempts: 5}}
	err = r.transaction(ctx, db, old, func(context.Context, *sqlite.Tx) error { t.Error("stale handler ran"); return nil })
	if !errors.Is(err, ErrClaimLost) {
		t.Fatal(err)
	}
	if err := next.complete(ctx, other); err != nil {
		t.Fatal(err)
	}
}
