package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func openQueue(t testing.TB) (*sql.DB, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jobs.db")
	open := func() *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(0)&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { testcases.Close(t, db) })
		return db
	}
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{os.DirFS("../../job/sqlite/migrations")}}
	if err := runner.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return open(), open()
}

func TestLostFailure(t *testing.T) {
	for _, mode := range []string{"park", "retry", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			db, other := openQueue(t)
			var events []report.Event
			ctx := report.WithSubscriber(t.Context(), "queue", func(_ context.Context, e report.Event) { events = append(events, e) })
			if err := Enqueue(ctx, db, "q", []byte("tea")); err != nil {
				t.Fatal(err)
			}
			var replacement Claim
			failure := errors.New("offline")
			r := Runner{Queue: "q"}
			switch mode {
			case "park":
				r.Attempts = 1
			case "invalid":
				failure = jobrun.ErrInvalidPayload
			}
			worked, err := r.Handle(func(ctx context.Context, _ int64, _ []byte) error {
				expire(t, ctx, other)
				var err error
				replacement, err = Take(ctx, other, "q")
				if err != nil {
					t.Fatal(err)
				}
				return failure
			}).PerformOne(ctx, db)
			if !worked || !errors.Is(err, ErrLost) || !errors.Is(err, failure) {
				t.Fatal(worked, err)
			}
			if attempt := jobrun.Attempt(err); attempt == nil || attempt.Recorded {
				t.Fatal("stale failure counted as progress", err)
			}
			if len(events) != 1 || events[0].Source != "grail.job" || !errors.Is(events[0].Err, ErrLost) {
				t.Fatal("expected one lost claim report", len(events))
			}
			if err := replacement.Finish(ctx, other); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func expire(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0"); err != nil {
		t.Fatal(err)
	}
}

func TestBusyAcknowledgement(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx := t.Context()
	if err := Enqueue(ctx, db, "q", []byte("tea")); err != nil {
		t.Fatal(err)
	}
	r := Runner{Queue: "q", Attempts: 1}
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
		worked, err := r.Handle(handle).PerformOne(ctx, db)
		if busy, ok := errors.AsType[*driver.Error](err); !ok || busy.Code() != sqlite3.SQLITE_BUSY || worked != want {
			t.Fatal(worked, err)
		}
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	expire(t, ctx, other)
	worked, err := r.Handle(handle).PerformOne(ctx, db)
	if !worked || !errors.Is(err, errExpired) || calls != 1 {
		t.Fatal(worked, err, calls)
	}
	if worked, err := r.Handle(handle).PerformOne(ctx, db); worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestRenewalCancelsStaleHandler(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := Enqueue(ctx, db, "q", []byte("tea")); err != nil {
		t.Fatal(err)
	}
	c, err := Take(ctx, db, "q")
	if err != nil {
		t.Fatal(err)
	}
	expire(t, ctx, other)
	next, err := Take(ctx, other, "q")
	if err != nil {
		t.Fatal(err)
	}
	// Put the first tick due without sleeping through a lease interval.
	r := Runner{Attempts: 2}
	err = r.execute(ctx, db, c, time.Now().Add(-jobrun.Lease/3), func(work context.Context, _ int64, _ []byte) error {
		<-work.Done()
		return work.Err()
	})
	if !errors.Is(err, ErrLost) || !errors.Is(err, context.Canceled) || ctx.Err() != nil {
		t.Fatal(err, ctx.Err())
	}
	if err := next.Finish(ctx, other); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkDelivery(b *testing.B) {
	for _, mode := range []string{"storage", "runner"} {
		b.Run(mode, func(b *testing.B) {
			db, _ := openQueue(b)
			ctx := b.Context()
			r := Runner{Queue: "labels"}
			payload := []byte(`{"product_id":7,"count":9,"revision":2}`)
			b.ReportAllocs()
			for b.Loop() {
				if err := Enqueue(ctx, db, r.Queue, payload); err != nil {
					b.Fatal(err)
				}
				if mode == "storage" {
					c, err := Take(ctx, db, r.Queue)
					if err != nil {
						b.Fatal(err)
					}
					if err := c.Finish(ctx, db); err != nil {
						b.Fatal(err)
					}
				} else if ok, err := r.Handle(func(context.Context, int64, []byte) error { return nil }).PerformOne(ctx, db); !ok || err != nil {
					b.Fatal(ok, err)
				}
			}
		})
	}
}

func TestTransactionRechecksClaim(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	if err := Enqueue(ctx, db, "labels", []byte("1")); err != nil {
		t.Fatal(err)
	}
	old, err := Take(ctx, db, "labels")
	if err != nil {
		t.Fatal(err)
	}
	expire(t, ctx, other)
	next, err := Take(ctx, other, "labels")
	if err != nil {
		t.Fatal(err)
	}
	r := Runner{Queue: "labels", Attempts: 5}
	err = r.transaction(ctx, db, old, func(context.Context, *sqlite.Tx) error { t.Error("stale handler ran"); return nil })
	if !errors.Is(err, ErrLost) {
		t.Fatal(err)
	}
	if err := next.Finish(ctx, other); err != nil {
		t.Fatal(err)
	}
}
