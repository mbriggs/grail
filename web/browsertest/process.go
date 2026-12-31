package browsertest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

const (
	startTime = 30 * time.Second
	stopTime  = 12 * time.Second // web.Serve gives requests ten seconds to finish.
)

// launch starts an application that stops before anything that setup prepared goes away,
// since cleanups run in reverse.
func (s *Suite) launch(t *testing.T, setup func(*testing.T, string) App) description {
	address, err := s.freeAddress(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(address)
	url := "http://localhost:" + port // Browsers allow passkeys here, but not on 127.0.0.1.
	app := setup(t, url)
	scratch := t.TempDir()
	told := description{URL: url, Mail: filepath.Join(scratch, "mail"), Values: app.Values}
	dir := app.Dir
	if dir == "" {
		dir = filepath.Join(scratch, "work")
	}
	for _, path := range []string{told.Mail, filepath.Join(scratch, "home"), filepath.Join(scratch, "tmp"), dir} {
		if err = os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := environment(scratch, address, told.Mail, app.Env)
	programs := []string{"."}
	if app.Worker != "" {
		programs = append(programs, app.Worker)
	}
	for i, pkg := range programs {
		path, buildErr := s.program(pkg)
		if buildErr != nil {
			t.Fatal(buildErr)
		}
		name := []string{"web", "worker"}[i]
		log := filepath.Join(scratch, name+".log")
		told.Logs = append(told.Logs, log)
		if name == "worker" {
			startProcess(t, path, dir, log, env)
			continue
		}
		ready := filepath.Join(scratch, "ready")
		p := startProcess(t, path, dir, log, append(env, "GRAIL_READY_FILE="+ready))
		if startErr := p.answers(s.ctx, address, ready); startErr != nil {
			t.Fatalf("%v\n%s", startErr, tail(log))
		}
	}
	return told
}

// environment has nothing from this machine but PATH, so that a test can't reach the
// developer's own database or accounts.
func environment(scratch, address, mail string, own map[string]string) []string {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // It never fails.
	env := map[string]string{
		"PATH": os.Getenv("PATH"), "HOME": filepath.Join(scratch, "home"), "TMPDIR": filepath.Join(scratch, "tmp"),
		"GRAIL_ADDR": address, "GRAIL_ENV": "test", "SECRET_KEY_BASE": hex.EncodeToString(secret), "MAIL_OUTBOX": mail,
	}
	maps.Copy(env, own)
	list := make([]string, 0, len(env))
	for name, value := range env {
		list = append(list, name+"="+value)
	}
	slices.Sort(list)
	return list
}

// freeAddress finds a port before setup runs, since links in mail need it. The system can
// offer a port again once it's closed, so no two applications of a suite get the same one.
func (s *Suite) freeAddress(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		listener, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		address := listener.Addr().String()
		if err := listener.Close(); err != nil {
			return "", err
		}
		if !s.taken[address] && !answersIPv6(ctx, address) {
			s.taken[address] = true
			return address, nil
		}
	}
}

// answersIPv6 says whether another program has the port on ::1, which a browser tries first
// for localhost.
func answersIPv6(ctx context.Context, address string) bool {
	_, port, _ := net.SplitHostPort(address)
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", net.JoinHostPort("::1", port))
	return err == nil && conn.Close() == nil
}

// process is the web or the worker.
type process struct {
	exited chan struct{}
	err    error // Set before exited closes.
}

func startProcess(t *testing.T, path, dir, log string, env []string) *process {
	t.Helper()
	file, err := os.Create(log) //nolint:gosec // The suite's own folder.
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path) //nolint:gosec,noctx // The suite built it, and the cleanup below stops it.
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, file, file
	ownGroup(cmd)
	err = cmd.Start()
	if closeErr := file.Close(); closeErr != nil || err != nil {
		t.Fatal(errors.Join(err, closeErr))
	}
	p := &process{exited: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.exited)
	}()
	t.Cleanup(func() {
		// Ask the process, since exited can close a moment after the program has gone.
		if errors.Is(cmd.Process.Signal(syscall.Signal(0)), os.ErrProcessDone) {
			<-p.exited
			t.Errorf("%s stopped by itself: %v\n%s", filepath.Base(log), p.err, tail(log))
		} else if !stopGently(cmd, p.exited, stopTime) {
			t.Errorf("%s didn't stop within %v\n%s", filepath.Base(log), stopTime, tail(log))
		} else if p.err != nil && !interrupted(cmd) {
			t.Errorf("%s failed while stopping: %v\n%s", filepath.Base(log), p.err, tail(log))
		}
		endGroup(cmd) // Programs that it started, such as ffmpeg.
	})
	return p
}

// stopGently interrupts a program, and kills it if it's still running after the wait.
func stopGently(cmd *exec.Cmd, ended <-chan struct{}, wait time.Duration) bool {
	interrupt(cmd)
	select {
	case <-ended:
		return true
	case <-time.After(wait):
		_ = cmd.Process.Kill()
		<-ended
		return false
	}
}

// answers waits until the web responds, or stops. Another program can take the address
// first, so web.Serve must say in the ready file that it has it.
func (p *process) answers(ctx context.Context, address, ready string) error {
	url := "http://" + address + "/up"
	ctx, cancel := context.WithTimeout(ctx, startTime)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}} // No proxy.
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	listens := false
	for {
		if !listens {
			said, _ := os.ReadFile(ready) //nolint:gosec // The suite's own folder.
			listens = string(said) == address
			if len(said) > 0 && !listens {
				return fmt.Errorf("the application listens on %s. Leave GRAIL_ADDR to the suite, which gave it %s", said, address)
			}
		}
		if listens {
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return err
			}
			if reply, err := client.Do(r); err == nil {
				_ = reply.Body.Close()
				if reply.StatusCode == http.StatusOK {
					return nil
				}
			}
		}
		select {
		case <-p.exited:
			return fmt.Errorf("the application stopped while starting: %w", p.err)
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.Canceled) {
				return errors.New("the browser tests are ending")
			}
			if !listens {
				return fmt.Errorf("the application didn't listen within %v. It must use web.Serve", startTime)
			}
			return fmt.Errorf("%s didn't answer within %v", url, startTime)
		case <-tick.C:
		}
	}
}

// tail returns the end of a log.
func tail(path string) string {
	data, err := os.ReadFile(path) //nolint:gosec // The suite's own log.
	if err != nil {
		return err.Error()
	}
	const most = 4 << 10
	return string(data[max(0, len(data)-most):])
}
