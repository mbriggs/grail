//go:build unix

package job

import (
	"context"
	"errors"
	"flag"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
)

const processQueue Queue[int] = "exec_test"

// The same command runs as parent and child, including application startup.
func TestExecHelper(t *testing.T) {
	dir := os.Getenv("GRAIL_EXEC_FIXTURE")
	if dir == "" {
		return
	}
	root, err := os.OpenRoot(dir)
	check(t, err)
	defer testcases.Close(t, root)
	db, err := pgxpool.New(t.Context(), os.Getenv("GRAIL_EXEC_DB"))
	check(t, err)
	defer db.Close()
	mode := os.Getenv("GRAIL_EXEC_MODE")
	marker := func(name string) {
		if err := root.WriteFile(name, nil, 0600); err != nil {
			panic(err)
		}
	}
	s := ExecSupervisor{Supervisor: Supervisor{Heartbeat: 100 * time.Millisecond, Timeout: 5 * time.Second, RestartDelay: 20 * time.Millisecond, OnError: func(err error) {
		switch {
		case errors.Is(err, errBootTimeout):
			marker("boot-timeout")
		case errors.Is(err, errShutdownTimeout):
			marker("shutdown-timeout")
		default:
			marker("exit-error")
		}
	}}, BootTimeout: 10 * time.Second, ShutdownTimeout: 4 * time.Second}
	if mode == "timeout" {
		s.ShutdownTimeout = 200 * time.Millisecond
	}
	if mode == "boot" {
		s.BootTimeout = 300 * time.Millisecond
	}
	grace := 3 * time.Second
	if mode == "timeout" {
		grace = 100 * time.Millisecond
	}
	worker := Worker{Interval: 10 * time.Millisecond, Grace: grace, Queues: []Poll{func(ctx context.Context) (bool, error) {
		return pollOne(ctx, db, processQueue.Handle(func(ctx context.Context, id int64, _ int) error {
			marker("running")
			switch mode {
			case "crash":
				// Commit a separate effect before acknowledgement. Only the
				// first delivery exits. The replacement can finish normally.
				var delivery int
				err := db.QueryRow(ctx, "INSERT INTO effects(job_id,pid) VALUES($1,$2) RETURNING delivery", id, os.Getpid()).Scan(&delivery)
				if err != nil {
					panic(err)
				}
				if delivery == 1 {
					os.Exit(23)
				}
			case "quit", "timeout":
				time.Sleep(15 * time.Second)
			default:
				for {
					if _, err := root.Stat("release"); err == nil {
						break
					}
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(10 * time.Millisecond):
					}
				}
			}
			marker("finished")
			return nil
		}))
	}}}
	boot := func(ctx context.Context) error {
		if _, ok := os.LookupEnv(childEnv); ok {
			panic("child marker leaked into handler")
		}
		marker("worker-boot")
		if mode == "childstartup" {
			<-ctx.Done()
		}
		if mode == "boot" || mode == "early" || mode == "late" {
			f, err := root.OpenFile("first", os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
			if err == nil {
				testcases.Close(t, f)
				if mode != "boot" {
					os.Exit(23)
				}
				time.Sleep(15 * time.Second)
			} else if !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		return nil
	}
	children := []Process{worker.Process("worker")}
	ctx := WithObserver(t.Context(), func(ctx context.Context, e Event) {
		if e.ProcessName == "worker" {
			if e.Kind == ProcessRegistered {
				if err := boot(ctx); err != nil {
					t.Error(err)
				}
				context.AfterFunc(ctx, func() { marker("stopping") })
			}
			if e.Kind == ProcessStopped {
				marker("stopped")
			}
		}
		if e.Kind == ChildReady && e.ChildPID > 0 && e.ProcessName == "worker" {
			marker("admitted")
		}
		if e.Kind == ChildExited && e.ChildPID > 0 && e.ProcessName == "worker" {
			marker("reaped")
		}
	})
	if mode == "crash" {
		runtime := Runtime{Worker: worker, Supervisor: s.Supervisor}
		check(t, runtime.RunProcesses(ctx, pg.Wrap(db)))
		return
	}
	if mode == "startup" {
		startup := pausedStartup{postgresProcesses{pg.Wrap(db)}, marker}
		check(t, s.runExec(ctx, startup, children))
		return
	}
	if mode == "late" {
		check(t, s.runExec(ctx, lateRegistration{postgresProcesses{pg.Wrap(db)}}, children))
		return
	}
	check(t, s.Run(ctx, pg.Wrap(db), children...))
}

// lateRegistration reaps a killed child just before its registration commits.
type lateRegistration struct{ postgresProcesses }

func (lateRegistration) reap(context.Context, string, string, int) error { return nil }

// Pause exactly after the real startup transaction and before any fork.
// Cancellation before prepareChildren would only test the database error.
type pausedStartup struct {
	postgresProcesses
	marker func(string)
}

func (db pausedStartup) prepareChildren(ctx context.Context, children []Process, scheduler *Scheduler) error {
	if err := db.postgresProcesses.prepareChildren(ctx, children, scheduler); err != nil {
		return err
	}
	db.marker("parent-boot")
	<-ctx.Done()
	return nil
}

type execFixture struct {
	t   *testing.T
	db  *pgxpool.Pool
	cmd *exec.Cmd
	dir string
}

func startExec(t *testing.T, mode string) *execFixture {
	t.Helper()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	dir := t.TempDir()
	exe, err := os.Executable()
	check(t, err)
	// #nosec G204 -- Run this test binary's supervisor fixture.
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestExecHelper$", "-test.timeout=40s")
	// Model a terminal foreground group without signaling the test runner.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Include the re-executed supervisor and workers in the test profile.
	if dir := flag.Lookup("test.gocoverdir"); dir != nil && dir.Value.String() != "" {
		cmd.Args = append(cmd.Args, "-test.gocoverdir="+dir.Value.String())
	}
	cmd.Env = append(os.Environ(), "GRAIL_EXEC_FIXTURE="+dir, "GRAIL_EXEC_MODE="+mode, "GRAIL_EXEC_DB="+db.Config().ConnString(), "GORACE=atexit_sleep_ms=0")
	// Each parallel fixture has its own log. Inheriting the test process's
	// output interleaves child panics with unrelated test results.
	log, err := os.CreateTemp(dir, "supervisor-*.log")
	check(t, err)
	cmd.Stdout, cmd.Stderr = log, log
	t.Cleanup(func() {
		if t.Failed() {
			data, err := os.ReadFile(log.Name())
			check(t, err)
			t.Logf("supervisor and worker output:\n%s", data)
		}
	})
	defer testcases.Close(t, log)
	check(t, cmd.Start())
	f := &execFixture{t: t, db: db, dir: dir, cmd: cmd}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
				t.Error(err)
			}
			if err := testcases.KillAndWait(cmd); err != nil {
				t.Error(err)
			}
		}
	})
	return f
}

func (f *execFixture) enqueue() {
	ctx := f.t.Context()
	check(f.t, pgx.BeginFunc(ctx, f.db, func(tx pgx.Tx) error { return processQueue.Enqueue(ctx, pg.WrapTx(tx), 1) }))
	f.wait("running")
}
func (f *execFixture) wait(name string) {
	f.t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(f.dir, name)); err == nil {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("timeout waiting for %s", name)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func (f *execFixture) signal(sig os.Signal) { f.t.Helper(); check(f.t, f.cmd.Process.Signal(sig)) }
func (f *execFixture) finish(killed bool) {
	f.t.Helper()
	expired := make(chan error, 1)
	timeout := time.AfterFunc(8*time.Second, func() { expired <- killWorker(f.cmd.Process) })
	err := f.cmd.Wait()
	if !timeout.Stop() {
		f.t.Fatalf("supervisor did not exit within 8s: kill %v, wait %v", <-expired, err)
	}
	if killed {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			f.t.Fatalf("expected SIGKILL, got %v", err)
		}
	} else {
		check(f.t, err)
	}
	waitProcesses(f.t, f.db, func(rows []jobadmin.ProcessStatus) bool { return len(rows) == 0 })
}

func TestExecSupervisor(t *testing.T) {
	t.Parallel()
	t.Run("restart only crashed worker", func(t *testing.T) {
		t.Parallel()
		f := startExec(t, "crash")
		rows := waitProcesses(t, f.db, func(rows []jobadmin.ProcessStatus) bool { return len(rows) == 2 })
		if rows[0].Name == "dispatcher" {
			rows[0], rows[1] = rows[1], rows[0]
		}
		old, sibling := rows[0], rows[1]
		if old.PID == sibling.PID || old.PID == f.cmd.Process.Pid || old.Supervisor != sibling.Supervisor {
			t.Fatal(rows)
		}
		ctx := t.Context()
		_, err := f.db.Exec(ctx, "CREATE TABLE effects(delivery serial PRIMARY KEY, job_id bigint, pid int)")
		check(t, err)
		f.enqueue()
		f.wait("exit-error")
		restarted := waitProcesses(t, f.db, func(rows []jobadmin.ProcessStatus) bool {
			return len(rows) == 2 && rows[0].ID == sibling.ID && rows[1].Name == "worker" && rows[1].PID != old.PID && rows[1].Supervisor == old.Supervisor
		})
		admin := processQueue
		check(t, admin.Pause(ctx, pg.Wrap(f.db)))
		stats, err := admin.Stats(ctx, pg.Wrap(f.db))
		check(t, err)
		if stats.Claimed != 1 || stats.Failed != 0 {
			t.Fatal("crash revoked an independent lease", stats)
		}
		_, err = f.db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE queue=$1", string(processQueue))
		check(t, err)
		stats, err = admin.Stats(ctx, pg.Wrap(f.db))
		check(t, err)
		if !stats.Paused || stats.Expired != 1 {
			t.Fatal(stats)
		}
		cleared, err := admin.clearReady(ctx, pg.Wrap(f.db))
		check(t, err)
		if cleared != 0 {
			t.Fatal("cleared a leased job", cleared)
		}
		check(t, admin.Resume(ctx, pg.Wrap(f.db)))
		f.wait("finished")
		f.signal(syscall.SIGTERM)
		f.finish(false)
		stats, err = admin.Stats(ctx, pg.Wrap(f.db))
		check(t, err)
		var jobs int
		var pids []int32
		check(t, f.db.QueryRow(ctx, "SELECT count(DISTINCT job_id), array_agg(pid ORDER BY delivery) FROM effects").Scan(&jobs, &pids))
		if stats != (Stats{}) || jobs != 1 || len(pids) != 2 || int(pids[0]) != old.PID || int(pids[1]) != restarted[1].PID {
			t.Fatal(stats, jobs, pids, old, restarted)
		}
	})
	for _, mode := range []string{"early", "boot", "late"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := startExec(t, mode)
			f.wait("worker-boot")
			if mode == "boot" {
				f.wait("boot-timeout")
			} else {
				f.wait("exit-error")
			}
			f.enqueue()
			check(t, os.WriteFile(filepath.Join(f.dir, "release"), nil, 0600))
			f.wait("finished")
			f.signal(syscall.SIGTERM)
			f.finish(false)
			if mode == "early" {
				if _, err := os.Stat(filepath.Join(f.dir, "boot-timeout")); !os.IsNotExist(err) {
					t.Fatal("early exit reported as a boot timeout")
				}
			}
		})
	}
	t.Run("termination during supervisor boot", func(t *testing.T) {
		t.Parallel()
		f := startExec(t, "startup")
		f.wait("parent-boot")
		f.signal(syscall.SIGTERM)
		f.finish(false)
		if _, err := os.Stat(filepath.Join(f.dir, "worker-boot")); !os.IsNotExist(err) {
			t.Fatal("worker started during shutdown")
		}
	})
	t.Run("termination during child boot", func(t *testing.T) {
		t.Parallel()
		f := startExec(t, "childstartup")
		f.wait("worker-boot")
		f.signal(syscall.SIGTERM)
		f.finish(false)
		f.wait("reaped")
		if _, err := os.Stat(filepath.Join(f.dir, "admitted")); !os.IsNotExist(err) {
			t.Fatal("worker admitted during shutdown")
		}
	})
	for _, sig := range []os.Signal{syscall.SIGTERM, os.Interrupt, os.Kill} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			f := startExec(t, "drain")
			f.enqueue()
			f.wait("admitted")
			f.signal(sig)
			f.wait("stopping")
			if sig == syscall.SIGTERM {
				f.signal(sig)
			}
			check(t, os.WriteFile(filepath.Join(f.dir, "release"), nil, 0600))
			f.wait("finished")
			f.wait("stopped")
			f.finish(sig == os.Kill)
			stats, err := processQueue.Stats(t.Context(), pg.Wrap(f.db))
			check(t, err)
			if stats != (Stats{}) {
				t.Fatal(stats)
			}
		})
	}
	for _, mode := range []string{"quit", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := startExec(t, mode)
			f.enqueue()
			if mode == "quit" {
				rows := waitProcesses(t, f.db, func(rows []jobadmin.ProcessStatus) bool { return len(rows) == 1 })
				// The worker must lead its own group before the terminal
				// sends QUIT to the supervisor's foreground group.
				if err := syscall.Kill(-int(rows[0].PID), 0); err != nil {
					t.Errorf("worker has no independent process group: %v", err)
				}
				check(t, syscall.Kill(-f.cmd.Process.Pid, syscall.SIGQUIT))
			} else {
				f.signal(syscall.SIGTERM)
			}
			f.finish(false)
			if mode == "timeout" {
				f.wait("shutdown-timeout")
			}
			if _, err := os.Stat(filepath.Join(f.dir, "finished")); !os.IsNotExist(err) {
				t.Fatal("expected forced termination")
			}
		})
	}
}

func TestExecSupervisorConfiguration(t *testing.T) {
	db := new(pgxpool.Pool) // No database access should be needed for invalid commands.
	p := Worker{Queues: []Poll{func(context.Context) (bool, error) { return false, nil }}}.Process("delivery")
	for _, s := range []ExecSupervisor{{BootTimeout: -1}, {ShutdownTimeout: -1}} {
		if err := s.Run(t.Context(), pg.Wrap(db), p); err == nil {
			t.Fatal("invalid timeout accepted")
		}
	}
	s := ExecSupervisor{}
	if err := s.Run(t.Context(), pg.Wrap(db), p, p); err == nil {
		t.Fatal("accepted duplicate child")
	}
	t.Setenv(childEnv, "other:delivery")
	if err := s.Run(t.Context(), pg.Wrap(db), p); err == nil {
		t.Fatal("accepted invalid child marker")
	}
}

// A child killed before its Grace is up leaves jobs that should have finished.
func TestExecOutlastsGrace(t *testing.T) {
	idle := []Poll{func(context.Context) (bool, error) { return false, nil }}
	for _, tc := range []struct{ grace, set, want time.Duration }{
		{0, 0, time.Minute},
		{2 * time.Minute, 0, 150 * time.Second},
		{0, 31 * time.Second, 31 * time.Second},
		{0, 30 * time.Second, 0},
		{time.Minute, 35 * time.Second, 0},
		{time.Duration(math.MaxInt64), 0, 0},
	} {
		s := ExecSupervisor{ShutdownTimeout: tc.set}
		_, err := s.settings([]Process{Dispatcher{}.Process("dispatch"), Worker{Queues: idle, Grace: tc.grace}.Process("slow"), Worker{Queues: idle, Grace: time.Second}.Process("quick")})
		if tc.want == 0 {
			if err == nil {
				t.Errorf("accepted %v for a Grace of %v", tc.set, tc.grace)
			}
		} else if err != nil || s.ShutdownTimeout != tc.want {
			t.Errorf("a Grace of %v and a timeout of %v gave %v, want %v (%v)", tc.grace, tc.set, s.ShutdownTimeout, tc.want, err)
		}
	}
	db := pg.Wrap(new(pgxpool.Pool))
	r := Runtime{Worker: Worker{Queues: idle}, ShutdownTimeout: time.Second}
	if err := r.Check(db); err == nil || !strings.Contains(err.Error(), "Grace") {
		t.Error(err)
	}
}

func TestExecCheck(t *testing.T) {
	p := Dispatcher{}.Process("dispatch")
	check(t, (ExecSupervisor{}).Check(p))
	for _, s := range []ExecSupervisor{{BootTimeout: -1}, {ShutdownTimeout: -1}, {Supervisor: Supervisor{Timeout: time.Second}}} {
		if s.Check(p) == nil {
			t.Fatal("accepted invalid deadlines", s)
		}
	}
}
