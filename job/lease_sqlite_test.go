package job

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	orm "github.com/mbriggs/grail/record/sqlite"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func enqueue(ctx context.Context, tx sqliteWriter, queue string, payload []byte) error {
	return sqliteEnqueueWith(ctx, tx, queue, payload, nil, time.Time{}, 0, 0, jobrun.Concurrency{}, 0)
}

func takeLease(ctx context.Context, db *sql.DB, queue string) (sqliteLease, error) {
	return sqliteSingle(queue).take(ctx, db, nil)
}

func TestClaimOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	// The oldest eligible job is the last row of the ID probe. Once
	// claimed, every subsequent claim has to look beyond that prefix.
	_, err := db.ExecContext(ctx, `INSERT INTO grail_jobs_pending(queue,payload,failed_at)
		VALUES ('other',x'00',NULL), ('labels',x'00',1);
		WITH RECURSIVE jobs(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM jobs WHERE i<127)
		INSERT INTO grail_jobs_pending(queue,payload,available_at)
		SELECT 'labels',x'00',4102444800000 FROM jobs;
		INSERT INTO grail_jobs_pending(queue,payload,available_at,token,attempts)
		VALUES ('labels',x'01',20,NULL,0), ('labels',x'02',10,'expired',1),
		       ('labels',x'03',0,NULL,0), ('labels',x'04',-1,NULL,0)`)
	if err != nil {
		t.Fatal(err)
	}
	for i, attempt := range []int{1, 2, 1, 1} {
		c, err := takeLease(ctx, other, "labels")
		if err != nil || c.ID != int64(130+i) || c.Attempt != attempt {
			t.Fatal(i, c, err)
		}
	}
	if _, err := takeLease(ctx, db, "labels"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("claimed unavailable work", err)
	}
}

// Keep the backlog constant. Include the write that returns the claimed
// job to its original position, except when there is no eligible job.
func BenchmarkClaimBacklog(b *testing.B) {
	for _, tc := range []struct {
		name        string
		size, ahead int
		due         int64
	}{
		{"single", 1, 0, 0},
		{"ready", 20000, 0, 0},
		{"busy", 20000, 8, 0},
		{"beyond", 20000, 32, 0},
		{"sparse", 20000, 19999, 0},
		{"scheduled", 20000, 0, 1},
		{"future", 20000, 20000, 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			ctx := b.Context()
			db, _ := openQueue(b)
			_, err := db.ExecContext(ctx, `WITH RECURSIVE jobs(i) AS (
				VALUES(1) UNION ALL SELECT i+1 FROM jobs WHERE i<?)
				INSERT INTO grail_jobs_pending(queue,payload,available_at)
				SELECT 'labels',x'01',CASE WHEN i<=? THEN 4102444800000 ELSE ? END FROM jobs`, tc.size, tc.ahead, tc.due)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				c, err := takeLease(ctx, db, "labels")
				if tc.ahead == tc.size {
					if !errors.Is(err, sql.ErrNoRows) {
						b.Fatal(c, err)
					}
					continue
				}
				if err != nil || c.ID != int64(tc.ahead+1) {
					b.Fatal(c, err)
				}
				if err := c.apply(ctx, db, "UPDATE grail_jobs_pending SET available_at=?,token=NULL,attempts=0", tc.due); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestDelayedWrite retries a write that found the database busy, after its claim
// expired, was returned or went to another worker. A failed write leaves an old claim available to the caller.
func TestDelayedWrite(t *testing.T) {
	t.Parallel()
	for _, op := range []struct {
		run  func(sqliteLease, context.Context, sqliteWriter) error
		name string
	}{
		{name: "renew", run: sqliteLease.renew},
		{name: "finish", run: sqliteLease.complete},
		{name: "release", run: sqliteLease.release},
	} {
		for _, history := range []string{"live", "expired", "reclaimed", "drained"} {
			t.Run(op.name+"/"+history, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				a, b := openQueue(t)
				if err := enqueue(ctx, a, "labels", []byte("tea")); err != nil {
					t.Fatal(err)
				}
				take := func(db *sql.DB, attempt int) sqliteLease {
					t.Helper()
					c, err := takeLease(ctx, db, "labels")
					if err != nil || c.Attempt != attempt || string(c.Payload) != "tea" {
						t.Fatal(c, err)
					}
					return c
				}
				first := take(a, 1)
				tx, err := b.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer testcases.Rollback(t, tx)
				err = op.run(first, ctx, a)
				if busy, ok := errors.AsType[*sqlite.Error](err); !ok || busy.Code() != sqlite3.SQLITE_BUSY {
					t.Fatalf("expected writer contention, got %v", err)
				}
				if history == "expired" || history == "reclaimed" {
					if _, err := tx.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0"); err != nil {
						t.Fatal(err)
					}
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				if history == "live" {
					checkLive(t, first, a, b, op.name)
					return
				}
				var next sqliteLease
				switch history {
				case "drained":
					if err := first.release(ctx, a); err != nil {
						t.Fatal(err)
					}
					next = take(b, 1)
				case "reclaimed":
					next = take(b, 2)
				}
				if err := op.run(first, ctx, a); !errors.Is(err, ErrClaimLost) {
					t.Fatalf("stale write: %v", err)
				}
				if history == "expired" {
					next = take(b, 2)
				}
				if next.ID != first.ID || next.token == first.token {
					t.Fatal("replacement identity")
				}
				if err := next.complete(ctx, b); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func checkLive(t *testing.T, c sqliteLease, a, b *sql.DB, operation string) {
	t.Helper()
	ctx := t.Context()
	switch operation {
	case "renew":
		if _, err := b.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at="+sqliteNow+"+30000"); err != nil {
			t.Fatal(err)
		}
		if err := c.renew(ctx, a); err != nil {
			t.Fatal(err)
		}
		var remaining int64
		if err := b.QueryRowContext(ctx, "SELECT available_at-"+sqliteNow+" FROM grail_jobs_pending").Scan(&remaining); err != nil || remaining <= 30000 || remaining > 60000 {
			t.Fatal(remaining, err)
		}
	case "release":
		if err := c.release(ctx, a); err != nil {
			t.Fatal(err)
		}
		next, err := takeLease(ctx, b, "labels")
		if err != nil || next.Attempt != 1 || next.token == c.token {
			t.Fatal(next, err)
		}
		return
	case "finish":
		if err := c.complete(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := takeLease(ctx, b, "labels"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

// The lease token and deadline must fence a handler even if its effects
// and the acknowledgement share the same transaction.
func TestCompetingLeaseCompletion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	workers := []*sql.DB{db, other}
	for _, pool := range workers {
		if _, err := pool.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE printed(revision INTEGER NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if err := enqueue(ctx, db, "labels", []byte("revision")); err != nil {
		t.Fatal(err)
	}
	original := raceForLease(t, workers)
	expire(t, db)
	stale := raceForLease(t, workers)
	if stale.ID != original.ID || stale.Attempt != 2 || string(stale.Payload) != "revision" {
		t.Fatal(stale)
	}
	printLabel := func(c sqliteLease, outcome error) error {
		return sqliteTransactionFunc(ctx, db, func(tx *orm.Tx) error {
			if _, err := tx.ExecContext(ctx, "INSERT INTO printed VALUES(?)", c.Attempt); err != nil {
				return err
			}
			if err := c.complete(ctx, tx); err != nil {
				return err
			}
			return outcome
		})
	}
	abort := errors.New("cancelled")
	if err := printLabel(stale, abort); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	expire(t, db)
	if err := printLabel(stale, nil); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("expired worker finished before replacement: %v", err)
	}
	replacement := raceForLease(t, workers)
	if replacement.ID != stale.ID || replacement.Attempt != 3 || !bytes.Equal(replacement.Payload, stale.Payload) {
		t.Fatal(replacement)
	}
	if err := printLabel(stale, nil); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("stale worker finished after replacement: %v", err)
	}
	if err := printLabel(replacement, nil); err != nil {
		t.Fatal(err)
	}
	if err := printLabel(replacement, nil); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("repeated completion: %v", err)
	}
	var n, rev, pending int
	if err := db.QueryRowContext(ctx, "SELECT count(*),min(revision),(SELECT count(*) FROM grail_jobs_pending) FROM printed").Scan(&n, &rev, &pending); err != nil || n != 1 || rev != 3 || pending != 0 {
		t.Fatal(n, rev, pending, err)
	}
}
func raceForLease(t *testing.T, workers []*sql.DB) sqliteLease {
	t.Helper()
	type result struct {
		err   error
		claim sqliteLease
	}
	start := make(chan struct{})
	results := make(chan result, len(workers))
	for _, db := range workers {
		go func() {
			<-start
			c, err := takeLease(t.Context(), db, "labels")
			results <- result{claim: c, err: err}
		}()
	}
	close(start)
	var winners []sqliteLease
	for range workers {
		r := <-results
		if r.err == nil {
			winners = append(winners, r.claim)
		} else if !errors.Is(r.err, sql.ErrNoRows) {
			t.Error(r.err)
		}
	}
	if len(winners) != 1 {
		t.Fatalf("got %d claims", len(winners))
	}
	return winners[0]
}
