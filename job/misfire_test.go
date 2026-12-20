//go:build !grail_sqlite

package job

import (
	"github.com/mbriggs/grail/internal/testdb"
	"testing"
	"time"
)

func TestRecurringCoalescesDowntime(t *testing.T) {
	db := testdb.Postgres(t, Migrations())
	task, err := Recurring("minute", "* * * * *", Queue[int]("reports"), 1, Options{})
	check(t, err)
	s := Scheduler{Static: []Task{task}}
	check(t, s.Sync(t.Context(), db))
	_, err = db.Exec(t.Context(), "UPDATE grail_jobs.recurring_tasks SET next_at=now()-interval '1 year'")
	check(t, err)
	before := time.Now()
	n, err := s.Tick(t.Context(), db)
	check(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	var next time.Time
	check(t, db.QueryRow(t.Context(), "SELECT next_at FROM grail_jobs.recurring_tasks").Scan(&next))
	if !next.After(before) {
		t.Fatal(next)
	}
	n, err = s.Tick(t.Context(), db)
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
}
