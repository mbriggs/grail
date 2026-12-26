package job

import (
	"fmt"
	"testing"
	"time"

	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestSQLiteRecurringCoalescesDowntime(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	// Run hourly, half an hour from now, so that no run comes due during the test.
	hourly := fmt.Sprintf("%d * * * *", (time.Now().Minute()+30)%60)
	s := Scheduler{Static: []Task{scheduleTask(t, "hourly", hourly, 1, Options{})}}
	mustOK(t, s.Sync(t.Context(), sqlite.Wrap(db)))
	setDue(t, db, time.Now().Add(-365*24*time.Hour))
	before := time.Now()
	tick(t, s, db, 1)
	tasks, err := jobadmin.RecurringTasks(t.Context(), sqlite.Wrap(db))
	mustOK(t, err)
	if len(tasks) != 1 || !tasks[0].NextRun.After(before) {
		t.Fatal(tasks)
	}
	tick(t, s, db, 0)
}
