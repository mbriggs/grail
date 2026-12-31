//go:build unix

package job

import (
	"context"
	"crypto/rand"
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

	"github.com/mbriggs/grail/record"
)

const childEnv = "GRAIL_JOB_CHILD"

// Run supervises each service in a separate Unix process. INT and TERM
// drain children. QUIT kills them immediately. Every invocation must
// open the same database, which must be file-backed for SQLite.
func (s ExecSupervisor) Run(ctx context.Context, db record.DB, children ...Process) error {
	store, err := processDatabase(db)
	if err != nil {
		return err
	}
	return s.runExec(ctx, store, children)
}

func (s ExecSupervisor) runExec(ctx context.Context, db processStore, children []Process) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if db.missing() {
		return errors.New("job: missing supervisor database")
	}
	children = bindProcesses(db.sqlite(), children)
	scheduler, err := s.settings(children)
	if err != nil {
		return err
	}
	if marker, ok := os.LookupEnv(childEnv); ok {
		return s.runChild(ctx, db, children, marker)
	}
	// Ordinary cancellation drains workers. Only QUIT may bypass the drain.
	quit, release := signal.NotifyContext(context.WithoutCancel(ctx), syscall.SIGQUIT)
	defer release()
	stopOnQuit := context.AfterFunc(quit, stop)
	defer stopOnQuit()
	path, err := os.Executable()
	if err != nil {
		return err
	}
	startup := operationContext(ctx)
	err = limitStartup(startup, db, limitsFor(ctx).app, func(ctx context.Context) error { return db.prepareChildren(ctx, children, scheduler) })
	if err != nil {
		threadError(startup, "startup", Event{Err: err})
		return err
	}
	group := rand.Text()
	var wg sync.WaitGroup
	for _, p := range children {
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() { s.watch(ctx, quit.Done(), db, path, group, p) })
	}
	s.maintain(ctx, db)
	wg.Wait()
	clearGroup(ctx, db, group)
	return nil
}

// clearGroup removes any registration that is left once every child has exited.
// PostgreSQL can still commit one that a killed child had sent, after watch reaped it.
func clearGroup(ctx context.Context, db processStore, group string) {
	clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := db.clear(clean, group); err != nil {
		threadError(operationContext(clean), "deregister", Event{Err: err})
	}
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
func (s ExecSupervisor) child(ctx context.Context, db processStore, p Process, group string) (result error) {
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
	defer closePipe(control, &result)
	defer closePipe(ready, &result)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Wait for permission to start polling. If shutdown begins during a
	// service startup, EOF cancels the child without admitting any work.
	accepted := make(chan struct{})
	go func() {
		defer cancel()
		var b [1]byte
		if _, err := io.ReadFull(control, b[:]); err == nil && b[0] == 1 {
			close(accepted)
			// A byte, EOF and a broken pipe all request the same drain.
			_, _ = control.Read(b[:])
		}
	}()
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	var r *registration
	err = limitStartup(ctx, db, limitsFor(ctx).call, func(ctx context.Context) (err error) {
		r, err = s.registerOne(ctx, db, p, group, host)
		return err
	})
	if err != nil {
		return err
	}
	r.ready = sync.OnceFunc(func() {
		if _, err := ready.Write([]byte{1}); err != nil {
			cancel()
		}
		if closeErr := ready.Close(); closeErr != nil {
			cancel()
		}
		select {
		case <-accepted:
		case <-ctx.Done():
		}
	})
	return s.runOnce(ctx, db, p, r)
}

// steadyChild is how long a child lives before its end no longer counts as a crash at the
// start. The parent can't tell a child's work from its cleanup, which takes up to five
// seconds for deregistering, and as long again for closing the application's pool.
const steadyChild = 30 * time.Second

func (s ExecSupervisor) watch(ctx context.Context, quit <-chan struct{}, db processStore, path, group string, p Process) {
	ctx = processContext(ctx, p, nil)
	var ends retries
	for ctx.Err() == nil {
		var ready time.Time
		pid, err := s.launch(ctx, quit, path, group, p.name, &ready)
		ranAWhile := !ready.IsZero() && time.Since(ready) >= steadyChild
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
			s.OnError(reported(ctx, err))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(ends.restart(ranAWhile, s.RestartDelay)):
		}
	}
}

// Some ends must close early to signal the peer. Still close every descriptor
// on setup failures and propagate errors other than a second close.
func closePipe(f *os.File, result *error) {
	if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		*result = errors.Join(*result, err)
	}
}

func (s ExecSupervisor) launch(ctx context.Context, quit <-chan struct{}, path, group, name string, started *time.Time) (pid int, result error) {
	control, writer, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer closePipe(control, &result)
	defer closePipe(writer, &result)
	reader, ready, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer closePipe(reader, &result)
	defer closePipe(ready, &result)
	// monitorChild owns cancellation so TERM can drain before a forced kill.
	// #nosec G204 G702 -- Re-exec the supervisor's own executable and original argv.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), path, os.Args[1:]...)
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
	if closeErr := errors.Join(control.Close(), ready.Close()); closeErr != nil {
		return cmd.Process.Pid, errors.Join(closeErr, killWorker(cmd.Process), cmd.Wait())
	}
	return s.monitorChild(ctx, quit, cmd, reader, writer, name, started)
}

func killWorker(p *os.Process) error {
	err := p.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func (s ExecSupervisor) monitorChild(ctx context.Context, quit <-chan struct{}, cmd *exec.Cmd, reader, writer *os.File, name string, ready *time.Time) (int, error) {
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	killAndWait := func(cause error) error {
		killErr := killWorker(cmd.Process)
		waitErr := <-exited
		// QUIT requests a kill. Preserve an unrelated exit, and keep the
		// full diagnostic if a timeout or a pipe failure forced the kill.
		var exit *exec.ExitError
		if cause == nil && errors.As(waitErr, &exit) && exit.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL {
			return killErr
		}
		return errors.Join(cause, killErr, waitErr)
	}
	booted := make(chan struct{})
	go func() {
		var b [1]byte
		if _, err := io.ReadFull(reader, b[:]); err == nil && b[0] == 1 {
			close(booted)
		}
	}()
	boot := time.NewTimer(s.BootTimeout)
	defer boot.Stop()
	//grail:loop daemon
	for {
		select {
		case err := <-exited:
			if err == nil && ctx.Err() == nil {
				err = errors.New("unexpected service exit")
			}
			return pid, err
		case <-booted:
			boot.Stop()
			booted, *ready = nil, time.Now()
			if ctx.Err() == nil {
				if _, err := writer.Write([]byte{1}); err != nil {
					return pid, killAndWait(err)
				}
				observer(ctx).emit(ctx, Event{Kind: ChildReady, ChildPID: pid, ProcessName: name})
			}
		case <-boot.C:
			return pid, killAndWait(errBootTimeout)
		case <-ctx.Done():
			if err := writer.Close(); err != nil {
				return pid, killAndWait(err)
			}
			select {
			case err := <-exited:
				return pid, err
			case <-quit:
				return pid, killAndWait(nil)
			case <-time.After(s.ShutdownTimeout):
				return pid, killAndWait(errShutdownTimeout)
			}
		}
	}
}

// Check validates the service group and child deadlines without
// registering signal handlers or starting any processes.
func (s ExecSupervisor) Check(children ...Process) error {
	_, err := s.settings(children)
	return err
}

func (s *ExecSupervisor) settings(children []Process) (*Scheduler, error) {
	if s.BootTimeout == 0 {
		s.BootTimeout = 5 * time.Minute
	}
	if s.BootTimeout < 0 {
		return nil, errors.New("job: invalid process deadlines")
	}
	scheduler, err := s.configure(children)
	if err != nil {
		return nil, err
	}
	s.ShutdownTimeout, err = shutdownTimeout(s.ShutdownTimeout, children)
	return scheduler, err
}
