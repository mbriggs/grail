package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func waitWorkers(t *testing.T, ctx context.Context, db *sql.DB, match func([]jobadmin.ProcessStatus) bool) []jobadmin.ProcessStatus {
	t.Helper()
	for {
		rows, err := jobadmin.Processes(ctx, sqlite.Wrap(db))
		mustOK(t, err)
		if match(rows) {
			return rows
		}
		select {
		case <-ctx.Done():
			t.Fatal("workers", rows, ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestSQLiteWorkerLifecycle(t *testing.T) {
	t.Parallel()
	db, reader := openQueue(t)
	records := sqlite.Wrap(db)
	// Configure WAL on both handles before starting concurrent activity.
	mustOK(t, db.PingContext(t.Context()))
	mustOK(t, reader.PingContext(t.Context()))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const q Queue[int] = "printer"
	mustOK(t, q.Submit(ctx, records, 7))
	var claim, started atomic.Int64
	parent, stop := context.WithCancel(job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.Claim {
			claim.Store(e.ProcessID)
		} else if e.Kind == job.Started {
			started.Store(e.ProcessID)
		}
	}))
	defer stop()
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	poll := q.Handle(func(_ context.Context, _ int64, value int) error {
		if value != 7 {
			t.Errorf("payload %d", value)
		}
		<-release
		return nil
	}).mustPoll(t, db)
	worker := job.Worker{Queues: []job.Poll{poll}, Grace: 10 * time.Second}
	idle := job.Worker{Concurrency: 2, Queues: []job.Poll{func(context.Context) (bool, error) { return false, nil }}}
	s := job.Supervisor{Heartbeat: 30 * time.Millisecond, Timeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- s.Run(parent, records, worker.Process("labels"), idle.Process("other")) }()
	rows := waitWorkers(t, ctx, reader, func(rows []jobadmin.ProcessStatus) bool {
		return len(rows) == 2 && rows[0].Active == 1 && started.Load() != 0
	})
	first := rows[0]
	if first.ID != started.Load() || first.ID != claim.Load() || first.Supervisor == "" || first.Supervisor != rows[1].Supervisor || first.Hostname == "" || first.PID != os.Getpid() || first.Expired || rows[1].Concurrency != 2 || rows[1].Active != 0 {
		t.Fatal(rows)
	}
	stop()
	waitWorkers(t, ctx, reader, func(rows []jobadmin.ProcessStatus) bool {
		return len(rows) == 1 && rows[0].ID == first.ID && rows[0].HeartbeatAt.After(first.HeartbeatAt) && rows[0].Active == 1
	})
	unblock()
	select {
	case err := <-done:
		mustOK(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	rows, err := jobadmin.Processes(ctx, records)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if stats, err := q.Stats(ctx, records); err != nil || stats != (job.Stats{}) {
		t.Fatal(stats, err)
	}
}

func TestSQLiteWorkerReplacement(t *testing.T) {
	t.Parallel()
	synctest.Test(t, checkWorkerReplacement)
}

func checkWorkerReplacement(t *testing.T) {
	db, reader := openQueue(t)
	// Configure WAL on both handles before starting concurrent activity.
	mustOK(t, db.PingContext(t.Context()))
	mustOK(t, reader.PingContext(t.Context()))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	parent, stop := context.WithCancel(ctx)
	var lost, failedCleanup atomic.Bool
	_, err := db.ExecContext(ctx, "CREATE TRIGGER fail_cleanup BEFORE DELETE ON grail_jobs_processes WHEN old.expires_at=0 BEGIN SELECT RAISE(ABORT,'cleanup fault'); END")
	mustOK(t, err)
	// The same heartbeat bounds SQLite operations. Drive it explicitly
	// so scheduler delays cannot masquerade as a failed registration.
	s := job.Supervisor{Heartbeat: 500 * time.Millisecond, Timeout: 5 * time.Second, RestartDelay: time.Millisecond, OnError: func(err error) {
		if errors.Is(err, job.ErrRegistrationLost) {
			lost.Store(true)
		} else if strings.Contains(err.Error(), "cleanup fault") {
			failedCleanup.Store(true)
		} else {
			t.Error(err)
			stop()
		}
	}}
	worker := job.Worker{Queues: []job.Poll{func(context.Context) (bool, error) { return false, nil }}}
	done := make(chan error, 1)
	go func() { done <- s.Run(parent, sqlite.Wrap(db), worker.Process("one"), worker.Process("two")) }()
	defer func() {
		stop()
		select {
		case runErr := <-done:
			mustOK(t, runErr)
		case <-ctx.Done():
			t.Error(ctx.Err())
		}
	}()
	synctest.Wait()
	rows, err := jobadmin.Processes(ctx, sqlite.Wrap(reader))
	mustOK(t, err)
	if len(rows) != 2 {
		t.Fatalf("startup: %v", rows)
	}
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_processes SET expires_at=0 WHERE id=?", rows[0].ID)
	mustOK(t, err)
	time.Sleep(s.Heartbeat - time.Nanosecond)
	synctest.Wait()
	if lost.Load() || failedCleanup.Load() {
		t.Fatal("replacement began before the first heartbeat")
	}
	time.Sleep(time.Nanosecond)
	synctest.Wait()
	if !lost.Load() || !failedCleanup.Load() {
		t.Fatal("missed registration loss or its cleanup failure")
	}
	time.Sleep(s.RestartDelay - time.Nanosecond)
	synctest.Wait()
	waiting, err := jobadmin.Processes(ctx, sqlite.Wrap(reader))
	mustOK(t, err)
	if len(waiting) != 2 || !waiting[0].Expired || waiting[1].Expired {
		t.Fatalf("before restart delay elapsed: %v", waiting)
	}
	time.Sleep(time.Nanosecond)
	synctest.Wait()
	next, err := jobadmin.Processes(ctx, sqlite.Wrap(reader))
	mustOK(t, err)
	if len(next) != 3 || !next[0].Expired || next[1].ID != rows[1].ID || next[2].Supervisor != rows[0].Supervisor || next[2].Name != "one" {
		t.Fatal(rows, next)
	}
	_, err = db.ExecContext(ctx, "DROP TRIGGER fail_cleanup")
	mustOK(t, err)
	if n, err := jobadmin.PruneProcesses(ctx, sqlite.Wrap(db), 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestSQLiteGroupStartup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, other := openQueue(t)
	old := Scheduler{Static: []Task{scheduleTask(t, "old", "@daily", 1, job.Options{})}}
	mustOK(t, old.Sync(ctx, sqlite.Wrap(db)))
	next := Scheduler{Static: []Task{scheduleTask(t, "new", "@daily", 2, job.Options{})}}
	var starts atomic.Int32
	s := job.Supervisor{}
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.ProcessRegistered {
			starts.Add(1)
			cancel()
		}
	})
	_, err := db.ExecContext(ctx, "CREATE TRIGGER refuse_service BEFORE INSERT ON grail_jobs_processes WHEN new.kind='dispatcher' BEGIN SELECT RAISE(ABORT,'refused'); END")
	mustOK(t, err)
	for _, group := range [][]job.Process{
		{next.Process("clock"), Dispatcher{}.Process("dispatch")},
		{next.Process("clock"), old.Process("other")},
		{Dispatcher{Interval: -1}.Process("bad")},
		{Scheduler{Interval: -1}.Process("bad")},
		{Scheduler{Static: []Task{{}}}.Process("bad")},
	} {
		if err := s.Run(ctx, sqlite.Wrap(db), group...); err == nil || starts.Load() != 0 {
			t.Fatal("started invalid group", err)
		}
		tasks, err := jobadmin.RecurringTasks(ctx, sqlite.Wrap(other))
		if err != nil || len(tasks) != 1 || tasks[0].Key != "old" {
			t.Fatal(tasks, err)
		}
		rows, err := jobadmin.Processes(ctx, sqlite.Wrap(other))
		if err != nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
	}
}

func TestSQLiteScheduledServices(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	db, other := openQueue(t)
	mustOK(t, other.PingContext(ctx))
	parent, stop := context.WithCancel(ctx)
	defer stop()
	d := Dispatcher{BatchSize: 3, Interval: time.Hour, MaintenanceInterval: 2 * time.Hour}
	clock := Scheduler{Interval: time.Hour, Static: []Task{scheduleTask(t, "daily", "@daily", 1, job.Options{})}}
	swept := make(chan int64, 3)
	parent = job.WithObserver(parent, func(_ context.Context, e job.Event) {
		if e.Kind == job.SweepStalledBatches {
			swept <- e.Affected
		}
	})
	s := job.Supervisor{Heartbeat: 30 * time.Millisecond, Timeout: 5 * time.Second, RestartDelay: time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- s.Run(parent, sqlite.Wrap(db), clock.Process("clock"), d.Process("dispatch")) }()
	await := func(want int64) {
		t.Helper()
		select {
		case got := <-swept:
			if got != want {
				t.Fatal("swept", got, want)
			}
		case err := <-done:
			t.Fatal("early exit", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	await(0)
	rows, err := jobadmin.Processes(ctx, sqlite.Wrap(other))
	if err != nil || len(rows) != 2 || rows[0].Kind != "scheduler" || rows[0].Dispatcher != nil || rows[1].Dispatcher == nil {
		t.Fatal(rows, err)
	}
	if got := *rows[1].Dispatcher; got != (jobadmin.DispatcherStatus{BatchSize: 3, Interval: time.Hour, MaintenanceInterval: 2 * time.Hour, ConcurrencyMaintenance: true, BatchMaintenance: true}) {
		t.Fatal(got)
	}
	const q Queue[int] = "reports"
	_, err = StartBatch(ctx, sqlite.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: "audit"}}, func(tx record.Tx, id job.BatchID) error { return q.EnqueueWith(ctx, tx, 1, job.Options{Batch: id}) })
	mustOK(t, err)
	if n, clearReadyErr := q.clearReady(ctx, db); n != 1 || clearReadyErr != nil {
		t.Fatal(n, clearReadyErr)
	}
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_recurring_tasks SET task_key='edited'; UPDATE grail_jobs_processes SET expires_at=0")
	mustOK(t, err)
	await(1)
	fresh := waitWorkers(t, ctx, other, func(p []jobadmin.ProcessStatus) bool { return len(p) == 2 && p[0].ID > rows[1].ID })
	if fresh[0].Supervisor != rows[0].Supervisor || fresh[1].Supervisor != rows[0].Supervisor {
		t.Fatal(fresh)
	}
	stop()
	mustOK(t, <-done)
	checkCounts(t, other, Queue[int]("audit"), job.Stats{Ready: 1})
	tasks, err := jobadmin.RecurringTasks(ctx, sqlite.Wrap(other))
	if err != nil || len(tasks) != 1 || tasks[0].Key != "edited" {
		t.Fatal(tasks, err)
	}
}

func TestSQLiteSchedulerReplicas(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, other := openQueue(t)
	parent, stop := context.WithCancel(ctx)
	defer stop()
	started := make(chan job.Event, 2)
	release := make(chan struct{})
	clock := Scheduler{Static: []Task{scheduleTask(t, "daily", "@daily", 5, job.Options{})}, Interval: time.Hour}
	parent = job.WithObserver(parent, func(ctx context.Context, p job.Event) {
		if p.Kind != job.ProcessRegistered {
			return
		}
		started <- p
		select {
		case <-release:
		case <-ctx.Done():
		}
	})
	done := make(chan error, 2)
	groups := map[string]bool{}
	for _, pool := range []*sql.DB{db, other} {
		_, err := pool.ExecContext(ctx, "PRAGMA busy_timeout=2000")
		mustOK(t, err)
		go func() { done <- (job.Supervisor{}).Run(parent, sqlite.Wrap(pool), clock.Process("clock")) }()
		select {
		case p := <-started:
			tasks, err := jobadmin.RecurringTasks(ctx, sqlite.Wrap(pool))
			if err != nil || len(tasks) != 1 || tasks[0].Key != "daily" || p.ProcessName != "clock" {
				t.Fatal(tasks, p, err)
			}
			rows, err := jobadmin.Processes(ctx, sqlite.Wrap(pool))
			if err != nil || len(rows) != len(groups)+1 || rows[len(rows)-1].ID != p.ProcessID {
				t.Fatal(rows, p, err)
			}
			groups[rows[len(rows)-1].Supervisor] = true
		case err := <-done:
			t.Fatal("early exit", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if len(groups) != 2 {
		t.Fatal(groups)
	}
	setDue(t, db, time.Now().Add(-time.Second))
	close(release)
	for {
		var n int
		mustOK(t, db.QueryRowContext(ctx, "SELECT count(*) FROM grail_jobs_recurring_executions").Scan(&n))
		if n > 0 {
			break
		}
	}
	stop()
	for range 2 {
		mustOK(t, <-done)
	}
	checkCounts(t, db, Queue[int]("reports"), job.Stats{Ready: 1})
}

func TestSQLiteServiceContention(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	mustOK(t, other.PingContext(ctx))
	parent, stop := context.WithCancel(ctx)
	defer stop()
	// The supervisor prunes in parallel with the dispatcher's registration.
	// take the competing writer only after that first DELETE releases it.
	start := make(chan struct{})
	release := make(chan struct{})
	pruned := make(chan error, 1)
	parent = job.WithObserver(parent, func(_ context.Context, e job.Event) {
		if e.Kind == job.ProcessRegistered {
			close(start)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		if e.Kind == job.ProcessesPruned {
			pruned <- e.Err
		}
	})
	busy := make(chan error, 1)
	d := Dispatcher{Interval: time.Hour, DisableBatchMaintenance: true, OnError: func(err error) { busy <- err }}
	const q Queue[int] = "labels"
	mustOK(t, q.SubmitWith(ctx, records, 1, job.Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "printer"}}))
	checkCounts(t, db, q, job.Stats{Scheduled: 1})
	_, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1")
	mustOK(t, err)
	done := make(chan error, 1)
	go func() { done <- (job.Supervisor{}).Run(parent, records, d.Process("dispatch")) }()
	select {
	case <-start:
	case doneErr := <-done:
		t.Fatal(doneErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case prunedErr := <-pruned:
		mustOK(t, prunedErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	tx, err := other.BeginTx(ctx, nil)
	mustOK(t, err)
	defer testcases.Rollback(t, tx)
	close(release)
	select {
	case busyErr := <-busy:
		if !strings.Contains(busyErr.Error(), "SQLITE_BUSY") {
			t.Fatal(busyErr)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stop()
	select {
	case doneErr := <-done:
		mustOK(t, doneErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mustOK(t, tx.Rollback())
	rows, err := jobadmin.Processes(ctx, records)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_processes SET expires_at=0")
	mustOK(t, err)
	if n, err := jobadmin.PruneProcesses(ctx, records, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := d.DispatchNext(ctx, records); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestSQLiteWorkerRegistration(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	file := filepath.Join(t.TempDir(), "shop.db")
	m := migrate.Runner{SQLitePath: file, Sources: []fs.FS{Migrations()}}
	mustOK(t, m.To(ctx, 11))
	db, err := sql.Open("sqlite", file)
	mustOK(t, err)
	defer testcases.Close(t, db)
	p := job.Worker{Queues: []job.Poll{func(context.Context) (bool, error) { t.Error("worker started"); return false, nil }}}.Process("printer")
	s := job.Supervisor{}
	if runErr := s.Run(ctx, sqlite.Wrap(db), p); runErr == nil {
		t.Fatal("missing schema")
	}
	mustOK(t, m.Migrate(ctx))
	for _, group := range [][]job.Process{{p, p}, {}} {
		if runErr := s.Run(ctx, sqlite.Wrap(db), group...); runErr == nil {
			t.Fatal("invalid group")
		}
	}
	_, err = db.ExecContext(ctx, "CREATE TRIGGER refuse BEFORE INSERT ON grail_jobs_processes WHEN new.name='other' BEGIN SELECT RAISE(ABORT,'refused'); END")
	mustOK(t, err)
	if runErr := s.Run(ctx, sqlite.Wrap(db), p, job.Worker{Queues: []job.Poll{func(context.Context) (bool, error) { return false, nil }}}.Process("other")); runErr == nil {
		t.Fatal("registration should fail")
	}
	if rows, sqLiteProcessesErr := jobadmin.Processes(ctx, sqlite.Wrap(db)); sqLiteProcessesErr != nil || len(rows) != 0 {
		t.Fatal(rows, sqLiteProcessesErr)
	}
	_, err = db.ExecContext(ctx, "INSERT INTO grail_jobs_processes(supervisor,name,kind,hostname,pid,concurrency,started_at,heartbeat_at,expires_at) VALUES('s','a','worker','h',1,1,1,1,2),('s','b','worker','h',2,1,1,1,3)")
	mustOK(t, err)
	if err := m.To(ctx, 11); err == nil {
		t.Fatal("lost registrations")
	}
	for range 2 {
		if n, err := jobadmin.PruneProcesses(ctx, sqlite.Wrap(db), 1); n != 1 || err != nil {
			t.Fatal(n, err)
		}
	}
	mustOK(t, m.To(ctx, 11))
	mustOK(t, m.Migrate(ctx))
}

func TestSQLiteSupervisorCheck(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	held, err := db.Conn(ctx)
	mustOK(t, err)
	defer testcases.Close(t, held)
	before := db.Stats().WaitCount
	task := scheduleTask(t, "daily", "@daily", 7, job.Options{})
	w := job.Worker{Queues: []job.Poll{func(context.Context) (bool, error) { panic("checked poll") }}}.Process("labels")
	s := job.Supervisor{}
	clock := Scheduler{Static: []Task{task}, TimeZone: "America/Toronto"}.Process("clock")
	mustOK(t, s.Check(w, clock, Dispatcher{}.Process("dispatch")))

	for _, child := range []job.Process{
		Scheduler{Static: []Task{task, task}}.Process("clock"),
		Scheduler{Static: []Task{{}}}.Process("clock"),
		Scheduler{TimeZone: "Bad/Zone"}.Process("clock"),
		Scheduler{Static: []Task{task}, TimeZone: "Bad/Zone"}.Process("clock"),
		Dispatcher{BatchSize: -1}.Process("dispatch"),
	} {
		problem := s.Check(w, child)
		if problem == nil {
			t.Fatal("check accepted invalid service", child)
		}
		if err := s.Run(ctx, sqlite.Wrap(db), w, child); err == nil || err.Error() != problem.Error() {
			t.Fatalf("check %v, startup %v", problem, err)
		}
	}
	if db.Stats().WaitCount != before {
		t.Fatal("invalid group attempted to acquire a writer")
	}
}
