//go:build unix

package sqlitejob

import (
	"context"
	"database/sql"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestSQLiteExecCheck(t *testing.T) {
	d := Dispatcher{}.Process("dispatch")
	s := job.ExecSupervisor{}
	mustOK(t, s.CheckSQLite(d))
	if s.Check(d) == nil {
		t.Fatal("PostgreSQL accepted SQLite dispatcher")
	}
	for _, invalid := range []job.ExecSupervisor{{BootTimeout: -time.Second}, {ShutdownTimeout: -time.Second}} {
		if invalid.CheckSQLite(d) == nil {
			t.Fatal("SQLite ignored invalid child deadlines")
		}
	}
}

const execLabels Queue[int] = "exec.labels"

func execDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate")
	mustOK(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { testcases.Close(t, db) })
	return db
}

// The same binary runs as supervisor, scheduler, dispatcher and worker.
// Reopening by path is essential. A new process cannot share a Go pool.
func TestSQLiteExecHelper(t *testing.T) {
	path := os.Getenv("GRAIL_SQLITE_EXEC_FILE")
	if path == "" {
		return
	}
	db := execDB(t, path)
	stopped := make(chan struct{})
	poll := execLabels.Handle(func(ctx context.Context, id int64, value int) error {
		var n int
		err := db.QueryRowContext(ctx, "INSERT INTO deliveries(job,pid,value) VALUES(?,?,?) RETURNING id", id, os.Getpid(), value).Scan(&n)
		if err != nil {
			return err
		}
		if n == 1 && os.Getenv("GRAIL_SQLITE_EXEC_CRASH") == "true" {
			os.Exit(23)
		}
		select {
		case <-stopped:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}).mustPoll(t, db)
	w := job.Worker{Queues: []job.Poll{poll}, Interval: 20 * time.Millisecond}
	ctx := job.WithObserver(t.Context(), func(ctx context.Context, e job.Event) {
		if e.Kind == job.ProcessRegistered && e.ProcessName == "labels" {
			context.AfterFunc(ctx, func() { close(stopped) })
		}
	})
	s := job.ExecSupervisor{Supervisor: job.Supervisor{Heartbeat: 100 * time.Millisecond, Timeout: 10 * time.Second, RestartDelay: 20 * time.Millisecond}, BootTimeout: 15 * time.Second, ShutdownTimeout: 10 * time.Second}
	clock := Scheduler{Interval: time.Hour, Static: []Task{scheduleTask(t, "daily", "@daily", 1, job.Options{})}}
	d := Dispatcher{BatchSize: 3, Interval: time.Hour}
	mustOK(t, s.RunSQLite(ctx, db, w.Process("labels"), clock.Process("clock"), d.Process("dispatch")))
}

func TestSQLiteExecSupervisor(t *testing.T) {
	for _, mode := range []string{"crash", "orphan", "drain"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			runSQLiteExec(t, mode)
		})
	}
}

func runSQLiteExec(t *testing.T, mode string) {
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.db")
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{Migrations()}}
	mustOK(t, runner.Migrate(t.Context()))
	db := execDB(t, path)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err := db.ExecContext(ctx, `CREATE TABLE deliveries(id INTEGER PRIMARY KEY,job INTEGER,pid INTEGER,value INTEGER);
 CREATE TRIGGER require_schedule BEFORE INSERT ON grail_jobs_processes
 WHEN NOT EXISTS (SELECT 1 FROM grail_jobs_recurring_tasks WHERE task_key='daily')
 BEGIN SELECT raise(ABORT,'registered before schedule sync'); END;`)
	mustOK(t, err)
	exe, err := os.Executable()
	mustOK(t, err)
	// #nosec G204 -- Run this test binary's supervisor fixture.
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestSQLiteExecHelper$", "-test.timeout=40s")
	if cover := flag.Lookup("test.gocoverdir"); cover != nil && cover.Value.String() != "" {
		cmd.Args = append(cmd.Args, "-test.gocoverdir="+cover.Value.String())
	}
	cmd.Env = append(os.Environ(), "GRAIL_SQLITE_EXEC_FILE="+path, "GORACE=atexit_sleep_ms=0")
	if mode == "crash" {
		cmd.Env = append(cmd.Env, "GRAIL_SQLITE_EXEC_CRASH=true")
	}
	log, err := os.CreateTemp(dir, "supervisor-*.log")
	mustOK(t, err)
	defer testcases.Close(t, log)
	cmd.Stdout, cmd.Stderr = log, log
	mustOK(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			if stopErr := testcases.KillAndWait(cmd); stopErr != nil {
				t.Error(stopErr)
			}
		}
		if t.Failed() {
			data, _ := os.ReadFile(log.Name())
			t.Log(string(data))
		}
	}()
	rows := waitWorkers(t, ctx, db, func(rows []jobadmin.ProcessStatus) bool { return len(rows) == 3 })
	services := map[string]jobadmin.ProcessStatus{}
	seen := map[int]bool{cmd.Process.Pid: true}
	for _, r := range rows {
		if seen[r.PID] || r.Supervisor == "" || r.Supervisor != rows[0].Supervisor {
			t.Fatal(rows)
		}
		seen[r.PID] = true
		services[r.Name] = r
	}
	if services["labels"].Kind != "worker" || services["clock"].Kind != "scheduler" || services["dispatch"].Dispatcher == nil || services["dispatch"].Dispatcher.BatchSize != 3 {
		t.Fatal(rows)
	}
	tasks, err := jobadmin.SQLiteRecurringTasks(ctx, db)
	if err != nil || len(tasks) != 1 || tasks[0].Key != "daily" {
		t.Fatal(tasks, err)
	}
	mustOK(t, execLabels.Submit(ctx, sqlite.Wrap(db), 7))
	worker := services["labels"]
	if mode == "crash" {
		rows = waitWorkers(t, ctx, db, func(rows []jobadmin.ProcessStatus) bool {
			if len(rows) != 3 {
				return false
			}
			for _, r := range rows {
				if r.Name == "labels" && r.ID != worker.ID {
					return true
				}
			}
			return false
		})
		for _, r := range rows {
			if r.Supervisor != worker.Supervisor {
				t.Fatal(rows)
			}
			if r.Name == "labels" {
				if r.PID == worker.PID {
					t.Fatal(rows)
				}
				worker = r
			} else if r.ID != services[r.Name].ID {
				t.Fatal("sibling replaced", rows)
			}
		}
		checkCounts(t, db, execLabels, jobadmin.Stats{Claimed: 1})
		expire(t, db)
	}
	waitWorkers(t, ctx, db, func(rows []jobadmin.ProcessStatus) bool {
		for _, r := range rows {
			if r.ID == worker.ID && r.Active == 1 {
				return true
			}
		}
		return false
	})
	if mode == "orphan" {
		mustOK(t, testcases.KillAndWait(cmd))
	} else {
		mustOK(t, cmd.Process.Signal(syscall.SIGTERM))
		mustOK(t, cmd.Wait())
	}
	waitWorkers(t, ctx, db, func(rows []jobadmin.ProcessStatus) bool { return len(rows) == 0 })
	checkCounts(t, db, execLabels, jobadmin.Stats{})
	var count, jobs, pids, last, value int
	mustOK(t, db.QueryRowContext(ctx, `SELECT count(*), count(distinct job), count(distinct pid),
 (SELECT pid FROM deliveries ORDER BY id DESC LIMIT 1), min(value) FROM deliveries`).Scan(&count, &jobs, &pids, &last, &value))
	want := 1
	if mode == "crash" {
		want = 2
	}
	if count != want || jobs != 1 || pids != want || last != worker.PID || value != 7 {
		t.Fatal(count, jobs, pids, last, value)
	}
}

func TestSQLiteExecStartup(t *testing.T) {
	s := job.ExecSupervisor{}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.ProcessRegistered {
			cancel()
			t.Error("launched children on startup error")
		}
	})
	p := Dispatcher{}.Process("dispatch")
	db, err := sql.Open("sqlite", ":memory:")
	mustOK(t, err)
	defer testcases.Close(t, db)
	if runSQLiteErr := s.RunSQLite(ctx, db, p); runSQLiteErr == nil || !strings.Contains(runSQLiteErr.Error(), "file-backed") {
		t.Fatal(runSQLiteErr)
	}

	file, reader := openQueue(t)
	old := Scheduler{Static: []Task{scheduleTask(t, "old", "@daily", 1, job.Options{})}}
	mustOK(t, old.Sync(ctx, file))
	_, err = file.ExecContext(ctx, `CREATE TRIGGER refuse_sync BEFORE INSERT ON grail_jobs_recurring_tasks
 BEGIN SELECT raise(ABORT,'blocked sync'); END`)
	mustOK(t, err)
	next := Scheduler{Static: []Task{scheduleTask(t, "new", "@daily", 2, job.Options{})}}
	if runSQLiteErr := s.RunSQLite(ctx, file, p, next.Process("clock")); runSQLiteErr == nil || !strings.Contains(runSQLiteErr.Error(), "blocked sync") {
		t.Fatal(runSQLiteErr)
	}
	tasks, err := jobadmin.SQLiteRecurringTasks(ctx, reader)
	if err != nil || len(tasks) != 1 || tasks[0].Key != "old" {
		t.Fatal(tasks, err)
	}
}
