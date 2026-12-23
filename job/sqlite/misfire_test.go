package sqlitejob

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestRecurringCoalescesDowntime(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	s := Scheduler{Static: []Task{scheduleTask(t, "minute", "* * * * *", 1, job.Options{})}}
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
