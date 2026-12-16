//go:build unix

package job

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const childEnv = "GRAIL_JOB_CHILD"

// Run owns INT, TERM and QUIT in a standalone worker command. Cancellation,
// INT and TERM drain the children. QUIT immediately kills them. A child that
// exits while the supervisor is running is reaped before its replacement starts.
func (s ExecSupervisor) Run(ctx context.Context, db *pgxpool.Pool, children ...Process) error {
	return s.runExec(ctx, processStore{pg: db}, children)
}

// RunSQLite re-executes one child per service. Each invocation must open
// the same SQLite file. The parent synchronizes static tasks before launch.
func (s ExecSupervisor) RunSQLite(ctx context.Context, db *sql.DB, children ...Process) error {
	return s.runExec(ctx, processStore{lite: db}, children)
}

func (s ExecSupervisor) runExec(ctx context.Context, db processStore, children []Process) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if db.pg == nil && db.lite == nil {
		return errors.New("job: missing supervisor database")
	}
	scheduler, err := s.settings(db.lite != nil, children)
	if err != nil {
		return err
	}
	if marker, ok := os.LookupEnv(childEnv); ok {
		return s.runChild(ctx, db, children, marker)
	}
	quit, release := signal.NotifyContext(context.Background(), syscall.SIGQUIT)
	defer release()
	stopOnQuit := context.AfterFunc(quit, stop)
	defer stopOnQuit()
	path, err := os.Executable()
	if err != nil {
		return err
	}
	startup := operationContext(ctx)
	if err = db.prepareChildren(startup, children, scheduler); err != nil {
		threadError(startup, "startup", Event{Err: err})
		return err
	}
	group := rand.Text()
	life := s.Lifecycle.start(ctx, ProcessInfo{Kind: "supervisor", Concurrency: len(children)}, s.OnError)
	defer life.exit(ctx)
	var wg sync.WaitGroup
	for _, p := range children {
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() { s.watch(ctx, quit.Done(), db, path, group, p) })
	}
	s.maintain(ctx, db)
	life.stop(ctx)
	wg.Wait()
	return nil
}

func (db processStore) prepareChildren(ctx context.Context, children []Process, scheduler *Scheduler) error {
	if db.pg != nil {
		if _, err := db.pg.Exec(ctx, "SELECT 1 FROM grail_jobs.processes LIMIT 0"); err != nil {
			return err
		}
		if scheduler != nil {
			return scheduler.Sync(ctx, db.pg)
		}
		return nil
	}
	var path string
	if err := db.lite.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		return err
	}
	if path == "" {
		return errors.New("job: SQLite child processes require a file-backed database")
	}
	if _, err := db.lite.ExecContext(ctx, "SELECT 1 FROM grail_jobs_processes LIMIT 0"); err != nil {
		return err
	}
	for _, p := range children {
		if p.sqlite != nil && p.sqlite.Sync != nil {
			return p.sqlite.sync(ctx, db.lite)
		}
	}
	return nil
}

func (db processStore) reap(ctx context.Context, group, name string, pid int) error {
	if db.lite != nil {
		_, err := db.lite.ExecContext(ctx, "DELETE FROM grail_jobs_processes WHERE supervisor=? AND name=? AND pid=?", group, name, pid)
		return err
	}
	_, err := db.pg.Exec(ctx, "DELETE FROM grail_jobs.processes WHERE supervisor=$1 AND name=$2 AND pid=$3", group, name, pid)
	return err
}

func (s ExecSupervisor) runChild(ctx context.Context, db processStore, children []Process, marker string) error {
	parent, rest, _ := strings.Cut(marker, ":")
	group, name, found := strings.Cut(rest, ":")
	if !found || group == "" || parent != strconv.Itoa(os.Getppid()) {
		return errors.New("job: invalid child configuration")
	}
	for _, p := range children {
		if p.name != name {
			continue
		}
		// Applications may spawn their own commands from a handler.
		if err := os.Unsetenv(childEnv); err != nil {
			return err
		}
		return s.child(ctx, db, p, group)
	}
	return errors.New("job: invalid child configuration")
}

// The parent keeps the write end of the control pipe. Even SIGKILL closes
// that end, initiating a normal drain in the orphaned worker.
func (s ExecSupervisor) child(ctx context.Context, db processStore, p Process, group string) error {
	// ExtraFiles are numbered from 3. Validate inherited descriptors
	// before changing their flags or writing readiness.
	for _, fd := range []int{3, 4} {
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil || st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
			return errors.New("job: missing supervisor pipes")
		}
		syscall.CloseOnExec(fd)
	}
	if err := syscall.SetNonblock(3, true); err != nil {
		return err
	}
	control := os.NewFile(3, "parent")
	ready := os.NewFile(4, "ready")
	defer control.Close()
	defer ready.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Wait for permission to start polling. If shutdown begins during a
	// service hook, EOF cancels the child without admitting any work.
	accepted := make(chan struct{})
	go func() {
		defer cancel()
		var b [1]byte
		if _, err := io.ReadFull(control, b[:]); err == nil && b[0] == 1 {
			close(accepted)
			control.Read(b[:])
		}
	}()
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	r, err := s.registerOne(ctx, db, p, group, host)
	if err != nil {
		return err
	}
	r.ready = sync.OnceFunc(func() {
		if _, err := ready.Write([]byte{1}); err != nil {
			cancel()
		}
		ready.Close()
		select {
		case <-accepted:
		case <-ctx.Done():
		}
	})
	return s.runOnce(ctx, db, p, r)
}

func (s ExecSupervisor) watch(ctx context.Context, quit <-chan struct{}, db processStore, path, group string, p Process) {
	ctx = processContext(ctx, p, nil)
	for ctx.Err() == nil {
		pid, err := s.launch(ctx, quit, path, group, p.name)
		if pid != 0 {
			// A killed child cannot deregister itself. The random group also
			// protects a different supervisor that happens to reuse the PID.
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			removeErr := db.reap(clean, group, p.name, pid)
			cancel()
			err = errors.Join(err, removeErr)
			observer(ctx).emit(ctx, Event{Kind: ChildExited, ChildPID: pid, ProcessName: p.name, Err: err})
		}
		if err != nil {
			err = fmt.Errorf("job: %s (pid %d): %w", p.name, pid, err)
			threadError(operationContext(context.WithoutCancel(ctx)), "child", Event{ProcessName: p.name, ChildPID: pid, Err: err})
			s.OnError(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.RestartDelay):
		}
	}
}

func (s ExecSupervisor) launch(ctx context.Context, quit <-chan struct{}, path, group, name string) (int, error) {
	control, writer, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer control.Close()
	defer writer.Close()
	reader, ready, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	defer ready.Close()
	cmd := exec.Command(path, os.Args[1:]...)
	// Terminal signals belong to the supervisor. In particular, a foreground
	// QUIT must not reach the Go runtime during child startup.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), childEnv+"="+strconv.Itoa(os.Getpid())+":"+group+":"+name)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{control, ready}
	if ctx.Err() != nil {
		return 0, nil
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	control.Close()
	ready.Close()
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	booted := make(chan struct{})
	go func() {
		var b [1]byte
		if _, err := io.ReadFull(reader, b[:]); err == nil && b[0] == 1 {
			close(booted)
		}
	}()
	boot := time.NewTimer(s.BootTimeout)
	defer boot.Stop()
	for {
		select {
		case err := <-exited:
			if err == nil && ctx.Err() == nil {
				err = errors.New("unexpected service exit")
			}
			return pid, err
		case <-booted:
			boot.Stop()
			booted = nil
			if ctx.Err() == nil {
				if _, err := writer.Write([]byte{1}); err != nil {
					cmd.Process.Kill()
					return pid, errors.Join(err, <-exited)
				}
				observer(ctx).emit(ctx, Event{Kind: ChildReady, ChildPID: pid, ProcessName: name})
			}
		case <-boot.C:
			cmd.Process.Kill()
			return pid, errors.Join(ErrBootTimeout, <-exited)
		case <-ctx.Done():
			writer.Close()
			select {
			case err := <-exited:
				return pid, err
			case <-quit:
				cmd.Process.Kill()
				<-exited
				return pid, nil
			case <-time.After(s.ShutdownTimeout):
				cmd.Process.Kill()
				return pid, errors.Join(ErrShutdownTimeout, <-exited)
			}
		}
	}
}

// Check validates the PostgreSQL group and child deadlines without
// registering signal handlers or starting any processes.
func (s ExecSupervisor) Check(children ...Process) error {
	_, err := s.settings(false, children)
	return err
}

// CheckSQLite validates the SQLite group and Unix deadlines without opening the file.
func (s ExecSupervisor) CheckSQLite(children ...Process) error {
	_, err := s.settings(true, children)
	return err
}

func (s *ExecSupervisor) settings(lite bool, children []Process) (*Scheduler, error) {
	if s.BootTimeout == 0 {
		s.BootTimeout = 5 * time.Minute
	}
	if s.ShutdownTimeout == 0 {
		s.ShutdownTimeout = 35 * time.Second
	}
	if s.BootTimeout < 0 || s.ShutdownTimeout < 0 {
		return nil, errors.New("job: invalid process deadlines")
	}
	return s.configure(lite, children)
}
