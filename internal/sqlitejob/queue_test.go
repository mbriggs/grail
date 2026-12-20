package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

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
		c, err := Take(ctx, other, "labels")
		if err != nil || c.ID != int64(130+i) || c.Attempt != attempt {
			t.Fatal(i, c, err)
		}
	}
	if _, err := Take(ctx, db, "labels"); !errors.Is(err, sql.ErrNoRows) {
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
				c, err := Take(ctx, db, "labels")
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

// TestDelayedWrite replays the Lease.tla histories on separate WAL
// connections. A failed write leaves an old claim available to the caller.
func TestDelayedWrite(t *testing.T) {
	for _, op := range []struct {
		run  func(Claim, context.Context, writer) error
		name string
	}{
		{name: "renew", run: Claim.Renew},
		{name: "finish", run: Claim.Finish},
		{name: "release", run: Claim.Release},
	} {
		for _, history := range []string{"live", "expired", "reclaimed", "drained"} {
			t.Run(op.name+"/"+history, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				a, b := openQueue(t)
				if err := Enqueue(ctx, a, "labels", []byte("tea")); err != nil {
					t.Fatal(err)
				}
				take := func(db *sql.DB, attempt int) Claim {
					t.Helper()
					c, err := Take(ctx, db, "labels")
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
				var next Claim
				switch history {
				case "drained":
					if err := first.Release(ctx, a); err != nil {
						t.Fatal(err)
					}
					next = take(b, 1)
				case "reclaimed":
					next = take(b, 2)
				}
				if err := op.run(first, ctx, a); !errors.Is(err, ErrLost) {
					t.Fatalf("stale write: %v", err)
				}
				if history == "expired" {
					next = take(b, 2)
				}
				if next.ID != first.ID || next.token == first.token {
					t.Fatal("replacement identity")
				}
				if err := next.Finish(ctx, b); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func checkLive(t *testing.T, c Claim, a, b *sql.DB, operation string) {
	t.Helper()
	ctx := t.Context()
	switch operation {
	case "renew":
		if _, err := b.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at="+now+"+30000"); err != nil {
			t.Fatal(err)
		}
		if err := c.Renew(ctx, a); err != nil {
			t.Fatal(err)
		}
		var remaining int64
		if err := b.QueryRowContext(ctx, "SELECT available_at-"+now+" FROM grail_jobs_pending").Scan(&remaining); err != nil || remaining <= 30000 || remaining > 60000 {
			t.Fatal(remaining, err)
		}
	case "release":
		if err := c.Release(ctx, a); err != nil {
			t.Fatal(err)
		}
		next, err := Take(ctx, b, "labels")
		if err != nil || next.Attempt != 1 || next.token == c.token {
			t.Fatal(next, err)
		}
		return
	case "finish":
		if err := c.Finish(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Take(ctx, b, "labels"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
