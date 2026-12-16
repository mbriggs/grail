package sqlitejob

import (
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// Both readers finish before any writer advances. The losing dispatcher
// cannot count the winner's jobs, including conflict discards.
func TestDispatchSnapshots(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	limit := jobrun.Concurrency{Key: "shared", DiscardOnConflict: true}
	for i := range 3 {
		if err := EnqueueWith(ctx, db, "print", []byte{byte(i)}, nil, time.Now().Add(time.Hour), int32(-i), limit, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1"); err != nil {
		t.Fatal(err)
	}
	a, err := plan(ctx, db, "", 3, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := plan(ctx, other, "print", 3, false)
	if err != nil {
		t.Fatal(err)
	}
	if n, released, err := a.apply(ctx, db); n != 3 || released != 0 || err != nil {
		t.Fatal(n, released, err)
	}
	if n, released, err := b.apply(ctx, other); n != 0 || released != 0 || err != nil {
		t.Fatal(n, released, err)
	}
	var n, id int
	if err := db.QueryRowContext(ctx, "SELECT count(*),max(id) FROM grail_jobs_pending").Scan(&n, &id); err != nil || n != 1 || id != 3 {
		t.Fatal(n, id, err)
	}
}

// The heartbeat is uncommitted when the dispatcher takes its WAL snapshot.
// Its newer deadline must win when the dispatcher acquires the writer.
func TestDispatchRenewal(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	for range 2 {
		if err := EnqueueWith(ctx, db, "print", []byte("1"), nil, time.Time{}, 0, jobrun.Concurrency{Key: "printer"}, 0); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Take(ctx, db, "print")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1 WHERE token IS NOT NULL"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Simulate the committed deadline becoming stale while a renewal is
	// already in flight, without depending on wall-clock sleeps.
	if _, err := tx.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at="+now+"+1000 WHERE id=?", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Renew(ctx, tx); err != nil {
		t.Fatal(err)
	}
	p, err := plan(ctx, other, "", 1, true)
	if err != nil || len(p.holders) != 1 || p.holders[0] != c.ID {
		t.Fatal(p, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n, released, err := p.apply(ctx, other); n != 0 || released != 0 || err != nil {
		t.Fatal(n, released, err)
	}
	if err := c.Finish(ctx, db); err != nil {
		t.Fatal(err)
	}
}

func TestDispatchIndexes(t *testing.T) {
	db, _ := openQueue(t)
	for _, tc := range []struct {
		query string
		arg   any
		want  string
	}{
		{expiredPage, 10, "SEARCH h USING INDEX grail_jobs_expiry"},
		{releasePage, "[1,2]", "SEARCH h USING INTEGER PRIMARY KEY"},
	} {
		rows, err := db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+tc.query, "", tc.arg)
		if err != nil {
			t.Fatal(err)
		}
		var plan string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan += detail + "\n"
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan, tc.want) || !strings.Contains(plan, "grail_jobs_waiters") {
			t.Fatal(plan)
		}
	}
}
