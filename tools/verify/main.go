// Command verify runs Grail's local verification tiers.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mbriggs/grail/tools/crap"
	"github.com/mbriggs/grail/tools/testlog"
)

const prefix = "github.com/mbriggs/grail/"
const all = prefix + "..."

type runner struct {
	progress *progress
	detail   *sliceResult
	ctx      context.Context //nolint:containedctx // Every subprocess inherits cancellation from this verification run.
	out      io.Writer
	tmp      string
	metrics  string
	env      []string
	fuzzJobs int
}

func (r runner) with(vars ...string) runner {
	r.env = append(slices.Clone(r.env), vars...)
	return r
}

func (r runner) command(name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(r.ctx, name, args...) //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
	cmd.Env = append(cmd.Environ(), r.env...)
	cmd.Stderr = r.out
	return cmd
}

func (r runner) run(name string, args ...string) error {
	cmd := r.command(name, args...)
	cmd.Stdout = r.out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", cmd, err)
	}
	return nil
}

func (r runner) setup(name string, args ...string) error {
	var output taskLog
	child := r
	child.out = &output
	if err := child.run(name, args...); err != nil {
		_, _ = r.out.Write(output.data.Bytes())
		return err
	}
	return nil
}

func (r runner) events(check []string, args ...string) error {
	return r.check(r.command("go", append([]string{"test", "-json"}, args...)...), check)
}

func (r runner) check(cmd *exec.Cmd, check []string) error {
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	var times testlog.PackageTimes
	if r.detail != nil && (r.detail.Name == "coverage" || r.detail.Name == "fast" || r.detail.Name == "report") {
		times = make(testlog.PackageTimes)
		r.detail.PackageMS = times
	}
	status := times.Run(append([]string{"-quiet"}, check...), pipe, r.out, r.out)
	// A malformed requirement may make the validator return before EOF.
	_, drainErr := io.Copy(io.Discard, pipe)
	err = errors.Join(drainErr, cmd.Wait())
	if status != 0 {
		return errors.Join(err, errors.New("test event validation failed"))
	}
	return err
}

// Child processes may write concurrently during a rolling upgrade.
type taskLog struct {
	data bytes.Buffer
	mu   sync.Mutex
}

func (l *taskLog) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.data.Write(data)
}

type task struct {
	name string
	work func(runner) error
}

func (r runner) parallel(limit int, tasks []task) error {
	if limit < 1 || len(tasks) == 0 {
		return errors.New("empty verification plan or invalid concurrency")
	}
	pending := make(chan task, len(tasks))
	for _, job := range tasks {
		pending <- job
	}
	close(pending)
	var mu sync.Mutex
	var failures []error
	var workers sync.WaitGroup
	for range min(limit, len(tasks)) {
		workers.Go(func() {
			for job := range pending {
				if r.ctx.Err() != nil {
					return
				}
				err := r.perform(job, &mu)
				if err != nil {
					mu.Lock()
					failures = append(failures, fmt.Errorf("%s: %w", job.name, err))
					mu.Unlock()
				}
			}
		})
	}
	workers.Wait()
	return errors.Join(append(failures, r.ctx.Err())...)
}

func setting(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func (r runner) database(work func(runner) error) (err error) {
	if os.Getenv("GRAIL_TEST_URL") != "" {
		return work(r)
	}
	dir := filepath.Join(r.tmp, "data")
	if err = r.setup("initdb", "--no-sync", "-D", dir, "-U", "grail", "-A", "trust", "-E", "UTF8", "--locale=C"); err != nil {
		return err
	}
	opts := "-k " + r.tmp + " -h '' -c fsync=off -c synchronous_commit=off -c full_page_writes=off -c autovacuum=off -c max_connections=500"
	defer func() {
		if _, statErr := os.Stat(filepath.Join(dir, "postmaster.pid")); statErr == nil {
			cleanup := r
			cleanup.ctx = context.WithoutCancel(r.ctx)
			err = errors.Join(err, cleanup.setup("pg_ctl", "-D", dir, "-m", "immediate", "-w", "stop"))
		}
	}()
	if err = r.setup("pg_ctl", "-D", dir, "-l", r.tmp+"/server.log", "-o", opts, "-w", "start"); err != nil {
		return err
	}
	return work(r.with("GRAIL_TEST_EPHEMERAL=1", "GRAIL_TEST_URL=postgres://grail@/postgres?host="+r.tmp+"&sslmode=disable"))
}

func fast(r runner) error {
	repeat := setting("GRAIL_REPEAT", "1")
	var names, required, pkgs []string
	for pkg, tests := range testlog.Suites() {
		pkgs = append(pkgs, pkg)
		for _, test := range tests {
			names = append(names, test)
			required = append(required, pkg+"."+test)
		}
	}
	slices.Sort(pkgs)
	err := r.events([]string{"-require", strings.Join(required, " "), "-repeat", repeat}, append([]string{"-count=" + repeat, "-shuffle=on", "-run", "^(" + strings.Join(names, "|") + ")$"}, pkgs...)...)
	return errors.Join(crap.CheckComplexity(r.out), err)
}

func (r runner) perform(job task, mu *sync.Mutex) error {
	start := time.Now()
	var log taskLog
	child := r
	child.out = &log
	child.progress = nil
	child.detail = &sliceResult{Name: job.name}
	if r.progress != nil {
		r.progress.start(job.name, start)
	}
	err := job.work(child)
	if r.progress != nil {
		return r.progress.complete(*child.detail, start, log.data.String(), err)
	}
	mu.Lock()
	defer mu.Unlock()
	if err != nil {
		_, _ = fmt.Fprintf(r.out, "FAIL %s\n%s", job.name, log.data.Bytes())
	}
	return err
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := execute(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		os.Exit(1)
	}
}

func execute(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	start := time.Now()
	if len(args) == 0 {
		args = []string{"fast"}
	}
	mode := args[0]
	if !validName(mode) {
		mode = "invalid"
	}
	p := &progress{tier: mode, out: stderr}
	release, err := hostSlot(ctx, mode, stderr)
	if err != nil {
		p.dir, _ = os.MkdirTemp("/tmp", "grail-verify-"+mode+"-"+start.UTC().Format("20060102T150405Z")+"-")
		return p.publish(start, stdout, p.finish("setup", start, "", err))
	}
	defer release()
	start = time.Now()
	stop := p.watch(ctx)
	err = p.run(ctx, args, start)
	stop()
	return p.publish(start, stdout, err)
}

func validName(name string) bool {
	return name != "" && strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

func (p *progress) run(ctx context.Context, args []string, start time.Time) error {
	tmp, err := os.MkdirTemp("/tmp", "grail-check.")
	if err != nil {
		return p.finish("setup", start, "", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	p.dir, err = os.MkdirTemp("/tmp", "grail-verify-"+p.tier+"-"+start.UTC().Format("20060102T150405Z")+"-")
	if err != nil {
		return p.finish("setup", start, "", err)
	}
	var setup taskLog
	r := runner{ctx: ctx, out: &setup, tmp: tmp, progress: p}
	if !strings.Contains(os.Getenv("GORACE"), "atexit_sleep_ms=") {
		r = r.with("GORACE=" + os.Getenv("GORACE") + " atexit_sleep_ms=0")
	}
	if p.tier != "fast" {
		r = r.with("GOMAXPROCS=" + setting("GOMAXPROCS", "3"))
	}
	err = r.plan(args)
	if err == nil {
		return nil
	}
	if !p.failed() {
		err = p.finish("setup", start, setup.data.String(), err)
	}
	return errors.Join(err, p.keep(tmp))
}

func (p *progress) failed() bool {
	for _, s := range p.results {
		if !s.Passed {
			return true
		}
	}
	return false
}

func (p *progress) keep(tmp string) error {
	var errs []error
	for _, name := range []string{"server.log", "coverage", "Replay/Observations.tla", "log", "containers"} {
		src := filepath.Join(tmp, name)
		if _, err := os.Stat(src); err == nil {
			errs = append(errs, os.Rename(src, filepath.Join(p.dir, filepath.Base(name))))
		}
	}
	return errors.Join(errs...)
}

func (r runner) plan(args []string) error {
	if n, err := strconv.Atoi(setting("GRAIL_REPEAT", "1")); err != nil || n < 1 {
		return errors.New("GRAIL_REPEAT must be positive")
	}
	mode := r.progress.tier
	if commands[mode].composite {
		return r.dispatch(mode, args[1:])
	}
	return r.parallel(1, []task{{mode, func(child runner) error { return child.dispatch(mode, args[1:]) }}})
}
