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
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/migrate"
)

func waitWorkers(t *testing.T, ctx context.Context, db *sql.DB, match func([]job.ProcessStatus) bool) []job.ProcessStatus {
	t.Helper()
	for {
		rows, err := job.SQLiteProcesses(ctx, db)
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
	// Configure WAL on both handles before starting concurrent activity.
	mustOK(t, db.PingContext(t.Context()))
	mustOK(t, reader.PingContext(t.Context()))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const q Queue[int] = "printer"
	mustOK(t, q.Enqueue(ctx, db, 7))
	var claim, started atomic.Int64
	parent, stop := context.WithCancel(job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		switch e.Kind {
		case job.Claim:
			claim.Store(e.ProcessID)
		case job.Started:
			started.Store(e.ProcessID)
		}
	}))
	defer stop()
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	poll := q.Poll(db, func(_ context.Context, _ int64, value int) error {
		if value != 7 {
			t.Errorf("payload %d", value)
		}
		<-release
		return nil
	})
	var phases []string
	hook := func(phase string) []job.ProcessHook {
		return []job.ProcessHook{func(_ context.Context, p job.ProcessInfo) error {
			if p.Name != "labels" || p.ID == 0 || p.Kind != "worker" {
				t.Errorf("hook %s: %+v", phase, p)
			}
			phases = append(phases, phase)
			return nil
		}}
	}
	worker := job.Worker{Queues: []job.Poll{poll}, Grace: 10 * time.Second, Lifecycle: job.Lifecycle{Start: hook("start"), Stop: hook("stop"), Exit: hook("exit")}}
	idle := job.Worker{Concurrency: 2, Queues: []job.Poll{func(context.Context) (bool, error) { return false, nil }}}
	s := job.Supervisor{Heartbeat: 30 * time.Millisecond, Timeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- s.RunSQLite(parent, db, worker.Process("labels"), idle.Process("other")) }()
	rows := waitWorkers(t, ctx, reader, func(rows []job.ProcessStatus) bool {
		return len(rows) == 2 && rows[0].Active == 1 && started.Load() != 0
	})
	first := rows[0]
	if first.ID != started.Load() || first.ID != claim.Load() || first.Supervisor == "" || first.Supervisor != rows[1].Supervisor || first.Hostname == "" || first.PID != os.Getpid() || first.Expired || rows[1].Concurrency != 2 || rows[1].Active != 0 {
		t.Fatal(rows)
	}
	stop()
	waitWorkers(t, ctx, reader, func(rows []job.ProcessStatus) bool {
		return len(rows) == 1 && rows[0].ID == first.ID && rows[0].HeartbeatAt.After(first.HeartbeatAt) && rows[0].Active == 1
	})
	unblock()
	select {
	case err := <-done:
		mustOK(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	rows, err := job.SQLiteProcesses(ctx, db)
	if err != nil || len(rows) != 0 || len(phases) != 3 || phases[0] != "start" || phases[1] != "stop" || phases[2] != "exit" {
		t.Fatal(rows, phases, err)
	}
	if stats, err := q.Stats(ctx, db); err != nil || stats != (job.Stats{}) {
		t.Fatal(stats, err)
	}
}

func TestSQLiteWorkerReplacement(t *testing.T) {
	t.Parallel()
	db, reader := openQueue(t)
	// Configure WAL on both handles before starting concurrent activity.
	mustOK(t, db.PingContext(t.Context()))
	mustOK(t, reader.PingContext(t.Context()))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	parent, stop := context.WithCancel(ctx)
	defer stop()
	var lost, failedCleanup atomic.Bool
	_, err := db.ExecContext(ctx, "CREATE TRIGGER fail_cleanup BEFORE DELETE ON grail_jobs_processes WHEN old.expires_at=0 BEGIN SELECT RAISE(ABORT,'cleanup fault'); END")
	mustOK(t, err)
	s := job.Supervisor{Heartbeat: 25 * time.Millisecond, Timeout: 5 * time.Second, RestartDelay: time.Millisecond, OnError: func(err error) {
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
	go func() { done <- s.RunSQLite(parent, db, worker.Process("one"), worker.Process("two")) }()
	rows := waitWorkers(t, ctx, reader, func(rows []job.ProcessStatus) bool { return len(rows) == 2 })
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_processes SET expires_at=0 WHERE id=?", rows[0].ID)
	mustOK(t, err)
	next := waitWorkers(t, ctx, reader, func(next []job.ProcessStatus) bool { return len(next) == 3 || parent.Err() != nil })
	if !lost.Load() || !failedCleanup.Load() || len(next) != 3 || !next[0].Expired || next[1].ID != rows[1].ID || next[2].Supervisor != rows[0].Supervisor || next[2].Name != "one" {
		t.Fatal(rows, next)
	}
	_, err = db.ExecContext(ctx, "DROP TRIGGER fail_cleanup")
	mustOK(t, err)
	if n, err := job.PruneSQLiteProcesses(ctx, db, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	stop()
	select {
	case err := <-done:
		mustOK(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestSQLiteWorkerRegistration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	file := filepath.Join(t.TempDir(), "shop.db")
	m := migrate.Runner{SQLitePath: file, Sources: []fs.FS{Migrations()}}
	mustOK(t, m.To(ctx, 11))
	db, err := sql.Open("sqlite", file)
	mustOK(t, err)
	defer db.Close()
	p := job.Worker{Queues: []job.Poll{func(context.Context) (bool, error) { t.Error("worker started"); return false, nil }}}.Process("printer")
	s := job.Supervisor{}
	if err := s.RunSQLite(ctx, db, p); err == nil {
		t.Fatal("missing schema")
	}
	mustOK(t, m.Migrate(ctx))
	for _, group := range [][]job.Process{{p, p}, {job.Scheduler{}.Process("clock")}, {job.Dispatcher{}.Process("dispatch")}, {}} {
		if err := s.RunSQLite(ctx, db, group...); err == nil {
			t.Fatal("invalid group")
		}
	}
	_, err = db.ExecContext(ctx, "CREATE TRIGGER refuse BEFORE INSERT ON grail_jobs_processes WHEN new.name='other' BEGIN SELECT RAISE(ABORT,'refused'); END")
	mustOK(t, err)
	if err := s.RunSQLite(ctx, db, p, job.Worker{Queues: []job.Poll{func(context.Context) (bool, error) { return false, nil }}}.Process("other")); err == nil {
		t.Fatal("registration should fail")
	}
	if rows, err := job.SQLiteProcesses(ctx, db); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	_, err = db.ExecContext(ctx, "INSERT INTO grail_jobs_processes(supervisor,name,kind,hostname,pid,concurrency,started_at,heartbeat_at,expires_at) VALUES('s','a','worker','h',1,1,1,1,2),('s','b','worker','h',2,1,1,1,3)")
	mustOK(t, err)
	if err := m.To(ctx, 11); err == nil {
		t.Fatal("lost registrations")
	}
	for range 2 {
		if n, err := job.PruneSQLiteProcesses(ctx, db, 1); n != 1 || err != nil {
			t.Fatal(n, err)
		}
	}
	mustOK(t, m.To(ctx, 11))
	mustOK(t, m.Migrate(ctx))
}
