package sqlitejob

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
)

func TestRecurringCoalescesDowntime(t *testing.T) {
	db, _ := openQueue(t)
	s := Scheduler{Static: []Task{scheduleTask(t, "minute", "* * * * *", 1, job.Options{})}}
	mustOK(t, s.Sync(t.Context(), db))
	setDue(t, db, time.Now().Add(-365*24*time.Hour))
	before := time.Now()
	tick(t, s, db, 1)
	tasks, err := jobadmin.SQLiteRecurringTasks(t.Context(), db)
	mustOK(t, err)
	if len(tasks) != 1 || !tasks[0].NextRun.After(before) {
		t.Fatal(tasks)
	}
	tick(t, s, db, 0)
}
