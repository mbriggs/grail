package job

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
)

// A staff page shows the number of jobs in each state, and the jobs behind each number.
func TestStates(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const busy, idle Queue[string] = "busy", "idle"
		table, claim, later := "grail_jobs.pending", "claim_token", "statement_timestamp()+interval '1 hour'"
		if isSQLite(db) {
			table, claim, later = "grail_jobs_pending", "token", sqliteNow+"+3600000"
		}
		change := func(id int64, set string) {
			t.Helper()
			n, err := db.Exec(ctx, "UPDATE "+table+" SET "+set+" WHERE id=$1", id)
			if check(t, err); n != 1 {
				t.Fatal("changed", n)
			}
		}
		submit := func(q Queue[string], opts Options) int64 { return submitted(t, db, q, opts) }
		check(t, idle.Pause(ctx, db))
		limited := Options{Concurrency: Concurrency{Key: "one"}}
		want := map[int64]State{
			submit(busy, limited):                                StateReady,
			submit(busy, limited):                                StateBlocked,
			submit(busy, Options{At: time.Now().Add(time.Hour)}): StateScheduled,
			submit(busy, Options{At: time.Now().Add(time.Hour), Concurrency: Concurrency{Key: "two"}}): StateScheduled,
		}
		claimed, expired, failed := submit(busy, Options{}), submit(busy, Options{}), submit(busy, Options{})
		change(claimed, claim+"='a',attempts=1,available_at="+later)
		change(expired, claim+"='b',attempts=1,available_at="+later)
		change(expired, "available_at="+database(db, "statement_timestamp()-interval '1 minute'", sqliteNow+"-60000"))
		change(failed, "attempts=3,last_error='broken',available_at="+database(db, "'infinity'", sqliteNow)+",failed_at="+database(db, "statement_timestamp()", sqliteNow))
		want[claimed], want[expired], want[failed] = StateClaimed, StateExpired, StateFailed

		all, err := List(ctx, db, Filter{Queue: "busy"}, Located{}, 10)
		check(t, err)
		if len(all) != len(want) || !slices.IsSortedFunc(all, func(a, b Located) int { return int(b.JobID - a.JobID) }) {
			t.Fatalf("got %d jobs: %+v", len(all), all)
		}
		for _, l := range all {
			waits := l.State == StateReady || l.State == StateBlocked || l.State == StateScheduled
			if hasWorker := l.State == StateClaimed || l.State == StateExpired; hasWorker == l.StartedAt.IsZero() {
				t.Errorf("job %d is %s and started at %v", l.JobID, l.State, l.StartedAt)
			}
			if l.State != want[l.JobID] || waits == l.DueAt.IsZero() || (l.Failure != nil) != (l.State == StateFailed) || l.EnqueuedAt.IsZero() {
				t.Errorf("job %d is %+v, want %s", l.JobID, l, want[l.JobID])
			}
		}
		queues, err := jobadmin.Stats(ctx, db)
		check(t, err)
		if len(queues) != 2 || queues[0].Queue != "busy" || queues[0].Paused || queues[1].Queue != "idle" || !queues[1].Paused || queues[1].Ready != 0 {
			t.Fatalf("got queues %+v", queues)
		}
		one, err := busy.Stats(ctx, db)
		check(t, err)
		one.Latency, queues[0].Latency = 0, 0
		if one != queues[0].Stats {
			t.Errorf("one queue has %+v, and among all it has %+v", one, queues[0].Stats)
		}
		if one.Waiting() != 2 { // The ready job and the expired one.
			t.Errorf("%d jobs wait for a worker", one.Waiting())
		}
		for state, count := range map[State]int64{StateReady: one.Ready, StateScheduled: one.Scheduled, StateBlocked: one.Blocked,
			StateClaimed: one.Claimed, StateExpired: one.Expired, StateFailed: one.Failed} {
			for _, queue := range []string{"", "busy"} {
				found, err := List(ctx, db, Filter{Queue: queue, State: state}, Located{}, 10)
				check(t, err)
				expected := 0
				for _, s := range want {
					if s == state {
						expected++
					}
				}
				if count != int64(expected) || len(found) != expected || slices.ContainsFunc(found, func(l Located) bool { return l.State != state }) {
					t.Errorf("%s in %q: counted %d, listed %+v", state, queue, count, found)
				}
			}
		}
		if found, err := List(ctx, db, Filter{Queue: "other"}, Located{}, 10); len(found) != 0 || err != nil {
			t.Error(found, err)
		}
	})
}

func submitted(t *testing.T, db record.DB, q Queue[string], opts Options) (id int64) {
	t.Helper()
	check(t, q.SubmitWith(t.Context(), db, "x", opts))
	check(t, record.ScanRow(t.Context(), db, "SELECT max(id) FROM "+database(db, "grail_jobs.pending", "grail_jobs_pending"), nil, &id))
	return id
}

func makeDue(t *testing.T, db record.DB) {
	t.Helper()
	_, err := db.Exec(t.Context(), database(db, "UPDATE grail_jobs.pending SET available_at=statement_timestamp()", "UPDATE grail_jobs_pending SET available_at="+sqliteNow))
	check(t, err)
}

func database(db record.DB, postgres, sqlite string) string {
	if isSQLite(db) {
		return sqlite
	}
	return postgres
}

func TestListPages(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		table := database(db, "grail_jobs.pending", "grail_jobs_pending")
		// An old job that failed last must come first. Two failed at the same time.
		minutes := []int{1, 9, 9, 30, 4}
		var ids []int64
		for _, ago := range minutes {
			id := submitted(t, db, lanes, Options{})
			ids = append(ids, id)
			at := database(db, "statement_timestamp()-$2*interval '1 minute'", sqliteNow+"-$2*60000")
			_, err := db.Exec(ctx, "UPDATE "+table+" SET failed_at="+at+",last_error='x',available_at="+database(db, "'infinity'", "0")+" WHERE id=$1", id, ago)
			check(t, err)
		}
		if isSQLite(db) { // Two statements don't share a time.
			_, err := db.Exec(ctx, "UPDATE "+table+" SET failed_at=(SELECT failed_at FROM "+table+" WHERE id=?1) WHERE id=?2", ids[1], ids[2])
			check(t, err)
		} else {
			_, err := db.Exec(ctx, "UPDATE "+table+" SET failed_at=(SELECT failed_at FROM "+table+" WHERE id=$1) WHERE id=$2", ids[1], ids[2])
			check(t, err)
		}
		for state, want := range map[State][]int64{
			StateFailed: {ids[0], ids[4], ids[2], ids[1], ids[3]},
			"":          {ids[4], ids[3], ids[2], ids[1], ids[0]},
		} {
			_, err := db.Exec(ctx, "UPDATE "+table+" SET queue='lanes'")
			check(t, err)
			var got []int64
			after := Located{}
			for range 6 {
				page, err := List(ctx, db, Filter{Queue: "lanes", State: state}, after, 1)
				check(t, err)
				if len(page) == 0 {
					break
				}
				got, after = append(got, page[0].JobID), page[0]
				if len(got) == 2 { // The last job of a page can be gone by the next one.
					_, err = db.Exec(ctx, "UPDATE "+table+" SET queue='elsewhere' WHERE id=$1", after.JobID)
					check(t, err)
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("state %q: got %v, want %v", state, got, want)
			}
		}
		for name, call := range map[string]func() ([]Located, error){
			"size":   func() ([]Located, error) { return List(ctx, db, Filter{}, Located{}, 0) },
			"state":  func() ([]Located, error) { return List(ctx, db, Filter{State: "lost' OR true"}, Located{}, 1) },
			"cursor": func() ([]Located, error) { return List(ctx, db, Filter{}, Located{JobID: -1}, 1) },
			"time": func() ([]Located, error) {
				return List(ctx, db, Filter{State: StateFailed}, Located{JobID: 1, Failure: &Failure{}}, 1)
			},
			"after": func() ([]Located, error) { return List(ctx, db, Filter{State: StateFailed}, Located{JobID: 1}, 1) },
		} {
			if found, err := call(); err == nil {
				t.Errorf("bad %s gave %v", name, found)
			}
		}
	})
}

func TestRetryingTask(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		task, err := Recurring("nightly", "0 3 * * *", lanes, "x", Options{})
		check(t, err)
		scheduler := Scheduler{Static: []Task{task}}
		check(t, scheduler.Sync(ctx, db))
		_, _, err = scheduler.RunNow(ctx, db, "nightly")
		check(t, err)
		retrying := func() bool {
			t.Helper()
			tasks, tasksErr := jobadmin.RecurringTasks(ctx, db)
			check(t, tasksErr)
			return tasks[0].Retrying
		}
		attempts, wait := 0, true
		poll, err := Runner[string]{Queue: lanes, Attempts: 2}.Handle(func(context.Context, int64, string) error {
			if attempts++; retrying() {
				t.Error("a running job counts as waiting")
			}
			if wait {
				wait, attempts = false, 0
				return WaitUntil(time.Now().Add(time.Hour), errors.New("busy"))
			}
			return errors.New("broken")
		}).Poll(db)
		check(t, err)
		if retrying() {
			t.Error("a new job counts as retrying")
		}
		_, _ = poll(ctx)
		if wait || retrying() {
			t.Error("a job that only waits counts as retrying")
		}
		makeDue(t, db)
		_, _ = poll(ctx)
		if attempts != 1 || !retrying() {
			t.Error("a job that waits for its next attempt doesn't count")
		}
		makeDue(t, db)
		_, _ = poll(ctx)
		if attempts != 2 || retrying() {
			t.Error("a job that gave up counts as retrying")
		}
	})
}

// Going on after a saved step is another attempt, but nothing failed.
func TestResumedTaskIsNotRetrying(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		task, err := Recurring("nightly", "0 3 * * *", lanes, "x", Options{})
		check(t, err)
		scheduler := Scheduler{Static: []Task{task}}
		check(t, scheduler.Sync(ctx, db))
		_, _, err = scheduler.RunNow(ctx, db, "nightly")
		check(t, err)
		runs := 0
		runner := Runner[string]{Queue: lanes, Attempts: 5, Resume: &ResumePolicy[string]{Wait: Fixed(0, 0)}}
		poll, err := runner.Handle(func(ctx context.Context, _ int64, _ string) error {
			runs++
			if stepErr := (Step{Name: "read"}).Run(ctx, func() error { return nil }); stepErr != nil {
				return stepErr
			}
			if runs == 2 {
				return WaitUntil(time.Now().Add(time.Hour), errors.New("busy"))
			}
			return errors.New("broken")
		}).Poll(db)
		check(t, err)
		for run, want := range []bool{false, false, true} {
			makeDue(t, db)
			_, _ = poll(ctx)
			tasks, err := jobadmin.RecurringTasks(ctx, db)
			check(t, err)
			if runs != run+1 || tasks[0].Retrying != want {
				t.Errorf("after %d runs Retrying is %v, want %v", runs, tasks[0].Retrying, want)
			}
		}
	})
}
