package sqlitejob

import (
	"database/sql"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestClaimPlan(t *testing.T) {
	db, _ := openQueue(t)
	check := func(query, arg string, multi bool) {
		t.Helper()
		rows, err := db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, "token", 60000, arg)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var plan strings.Builder
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan.WriteString(detail + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		sorts := 1
		if multi {
			sorts++
			if !strings.Contains(plan.String(), "SEARCH p USING INTEGER PRIMARY KEY") {
				t.Fatal(plan.String())
			}
		}
		for _, index := range []string{"grail_jobs_priority", "grail_jobs_ready"} {
			if !strings.Contains(plan.String(), index+" (queue=?") || strings.Count(plan.String(), "TEMP B-TREE") > sorts {
				t.Fatal(plan.String())
			}
		}
	}
	check(claimSQL, "labels", false)
	for _, global := range []bool{true, false} {
		sel, err := NewSelector([]string{"labels", "mail", "reports"}, global)
		if err != nil {
			t.Fatal(err)
		}
		check(sel.query, sel.names, true)
	}
}

// Due times decrease with ID. Taking the first entry from the time index
// would choose the youngest job.
func backlog(t testing.TB, ahead, due int) (*sql.DB, *sql.DB) {
	t.Helper()
	db, other := openQueue(t)
	_, err := db.ExecContext(t.Context(), `WITH RECURSIVE jobs(i) AS (
 VALUES(1) UNION ALL SELECT i+1 FROM jobs WHERE i<?)
 INSERT INTO grail_jobs_pending(queue,payload,available_at)
 SELECT 'labels',x'01',CASE WHEN i<=? THEN 4102444800000 ELSE -i END FROM jobs`, ahead+due, ahead)
	if err != nil {
		t.Fatal(err)
	}
	return db, other
}

func TestClaimTail(t *testing.T) {
	for _, ahead := range []int{31, 32, 33, 127, 128, 129, 20000} {
		db, other := backlog(t, ahead, 65)
		for i := 1; i <= 65; i++ {
			c, err := Take(t.Context(), db, "labels")
			if err != nil || c.ID != int64(ahead+i) {
				t.Fatal(ahead, i, c, err)
			}
			db, other = other, db
		}
		if _, err := Take(t.Context(), db, "labels"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(ahead, err)
		}
	}
}

// Confirm SQLITE_BUSY before starting the claim. Measure until a competing
// immediate transaction succeeds, including polling and scheduling overhead.
// Roll back both transactions to repeat with the exact same queue.
func BenchmarkClaimWriterWait(b *testing.B) {
	for _, tc := range []struct {
		name       string
		ahead, due int
	}{
		{"one", 32, 1},
		{"small", 32, 128},
		{"large", 32, 20000},
		{"dense", 32, 100000},
		{"sparse", 20000, 33},
		{"fallback", 128, 20000},
		{"deep", 20000, 20000},
		{"mixed", 20000, 20000},
		{"urgent", 32, 20000},
		{"global", 32, 20000},
		{"ordered", 32, 20000},
		{"key20", 0, 20},
		{"key20000", 0, 20000},
	} {
		b.Run(tc.name, func(b *testing.B) {
			db, other := backlog(b, tc.ahead, tc.due)
			ctx := b.Context()
			want := int64(tc.ahead + 1)
			keyed := strings.HasPrefix(tc.name, "key")
			if keyed {
				if _, err := db.ExecContext(ctx, `UPDATE grail_jobs_pending SET key_digest=zeroblob(32),capacity=1,duration_ms=180000,
     reserved_until=CASE WHEN id=1 THEN 4102444800000 END,admission=CASE WHEN id=1 THEN 'ready' ELSE 'blocked' END`); err != nil {
					b.Fatal(err)
				}
			}
			multi := tc.name == "global" || tc.name == "ordered"
			if tc.name == "mixed" || tc.name == "urgent" || multi {
				want = int64(tc.ahead + tc.due)
				if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET priority=CASE WHEN id<=? THEN -10 WHEN id=? THEN -5 ELSE id%4 END", tc.ahead, want); err != nil {
					b.Fatal(err)
				}
			}
			query, arg := claimSQL, "labels"
			if multi {
				sel, err := NewSelector([]string{"mail", "labels", "reports"}, tc.name == "global")
				if err != nil {
					b.Fatal(err)
				}
				query, arg = sel.query, sel.names
			}
			var total time.Duration
			for b.Loop() {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					b.Fatal(err)
				}
				if rival, err := other.BeginTx(ctx, nil); err == nil {
					rival.Rollback()
					b.Fatal("writer did not contend")
				} else if busy, ok := errors.AsType[*sqlite.Error](err); !ok || busy.Code() != sqlite3.SQLITE_BUSY {
					b.Fatal(err)
				}
				done := make(chan error, 1)
				start := time.Now()
				go func() {
					var c Claim
					row := tx.QueryRowContext(ctx, query, "token", 60000, arg)
					var err error
					if multi {
						var name string
						err = row.Scan(&c.ID, &c.Attempt, &c.Payload, &c.counts, &name)
						if name != "labels" {
							err = errors.Join(err, errors.New("wrong queue"))
						}
					} else {
						err = row.Scan(&c.ID, &c.Attempt, &c.Payload, &c.counts)
					}
					if c.ID != want || c.Attempt != 1 || len(c.Payload) != 1 || c.Payload[0] != 1 {
						err = errors.Join(err, errors.New("wrong claim"))
					}
					if keyed && err == nil {
						c.token = "token"
						err = c.Finish(ctx, tx)
						var id int64
						if err == nil {
							err = tx.QueryRowContext(ctx, "SELECT id FROM grail_jobs_pending INDEXED BY grail_jobs_ready WHERE failed_at IS NULL AND admission='ready' AND queue='labels'").Scan(&id)
						}
						if id != 2 {
							err = errors.Join(err, errors.New("wrong promotion"))
						}
					}
					done <- errors.Join(err, tx.Rollback())
				}()
				for {
					rival, err := other.BeginTx(ctx, nil)
					if err == nil {
						total += time.Since(start)
						if err := rival.Rollback(); err != nil {
							b.Fatal(err)
						}
						break
					}
					if busy, ok := errors.AsType[*sqlite.Error](err); !ok || busy.Code() != sqlite3.SQLITE_BUSY {
						b.Fatal(err)
					}
					runtime.Gosched()
				}
				if err := <-done; err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(total.Nanoseconds())/float64(b.N), "ns/wait")
		})
	}
}
