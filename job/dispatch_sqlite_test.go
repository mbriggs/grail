package job

import (
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
)

// Both readers finish before any writer advances. The losing dispatcher
// cannot count the winner's jobs, including conflict discards.
func TestDispatchSnapshots(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	limit := jobrun.Concurrency{Key: "shared", OnConflict: jobrun.Discard}
	for i := range 3 {
		if err := sqliteEnqueueWith(ctx, db, "print", []byte{byte(i)}, nil, time.Now().Add(time.Hour), 0, int32(-i), limit, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1"); err != nil {
		t.Fatal(err)
	}
	a, err := sqlitePlan(ctx, db, "", 3, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := sqlitePlan(ctx, other, "print", 3, false, nil)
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
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	for range 2 {
		if err := sqliteEnqueueWith(ctx, db, "print", []byte("1"), nil, time.Time{}, 0, 0, jobrun.Concurrency{Key: "printer"}, 0); err != nil {
			t.Fatal(err)
		}
	}
	c, err := takeLease(ctx, db, "print")
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1 WHERE token IS NOT NULL"); execErr != nil {
		t.Fatal(execErr)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	// Simulate the committed deadline becoming stale while a renewal is
	// already in flight, without depending on wall-clock sleeps.
	if _, execErr := tx.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at="+sqliteNow+"+1000 WHERE id=?", c.ID); execErr != nil {
		t.Fatal(execErr)
	}
	if renewErr := c.renew(ctx, tx); renewErr != nil {
		t.Fatal(renewErr)
	}
	p, err := sqlitePlan(ctx, other, "", 1, true, nil)
	if err != nil || len(p.holders) != 1 || p.holders[0] != c.ID {
		t.Fatal(p, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n, released, err := p.apply(ctx, other); n != 0 || released != 0 || err != nil {
		t.Fatal(n, released, err)
	}
	if err := c.complete(ctx, db); err != nil {
		t.Fatal(err)
	}
}

func TestDispatchIndexes(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	for _, tc := range []struct {
		query string
		arg   any
		want  string
	}{
		{sqliteExpiredPage, 10, "SEARCH h USING INDEX grail_jobs_expiry"},
		{sqliteReleasePage, "[1,2]", "SEARCH h USING INTEGER PRIMARY KEY"},
	} {
		plan := testdb.SQLitePlan(t, db, tc.query, "", tc.arg)
		if !strings.Contains(plan, tc.want) || !strings.Contains(plan, "grail_jobs_waiters") {
			t.Fatal(plan)
		}
	}
}
