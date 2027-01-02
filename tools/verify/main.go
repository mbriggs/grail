// Command verify checks Grail. Run bin/verify before each commit, and bin/verify slow on the
// committed code before applications take it. Both take the names of parts to run alone, and
// bin/verify ./job runs the tests of one package.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := verify(ctx, os.Args[1:], os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// A part is one check with its own log.
type part struct {
	run      func(runner) error
	name     string
	needs    string // programs, a|b for either of two, and $VARIABLES that name an existing path
	database bool
}

// Parts of a wave run at once, up to its limit.
type wave struct {
	parts []part
	limit int
}

// A runner starts the commands of one part.
type runner struct {
	ctx      context.Context //nolint:containedctx // Every command stops with the run.
	out      io.Writer       // what the user sees
	log      io.Writer       // everything the part's commands print
	packages map[string]int64
	dir      string // where commands start, if not here
	tmp      string // deleted after the run
	logs     string // kept if the run fails
	env      []string
	times    int
}

func (r runner) with(vars ...string) runner {
	r.env = slices.Concat(r.env, vars)
	return r
}

func (r runner) in(dir string) runner {
	r.dir = dir
	return r
}

func (r runner) command(name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(r.ctx, name, args...) //nolint:gosec // The parts name every command.
	cmd.Dir = r.dir
	cmd.Env = append(cmd.Environ(), r.env...)
	cmd.Stdout, cmd.Stderr = r.log, r.log
	return cmd
}

func (r runner) run(name string, args ...string) error {
	cmd := r.command(name, args...)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", cmd, err)
	}
	return nil
}

func (r runner) read(name string, args ...string) (string, error) {
	cmd := r.command(name, args...)
	cmd.Stdout = nil
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w", cmd, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func verify(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("verify", flag.ContinueOnError)
	flags.SetOutput(out)
	times := flags.Int("times", 1, "fuzz, serve and repeat schedules this many times longer")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *times < 1 {
		return errors.New("-times must be positive")
	}
	name, waves, err := choose(flags.Args())
	if err != nil {
		return err
	}
	if missing := missing(waves); len(missing) > 0 {
		return fmt.Errorf("install or set %s first. See .agents/skills/verify-grail/SKILL.md", strings.Join(missing, ", "))
	}
	release, err := lock(ctx, out)
	if err != nil {
		return err
	}
	defer release()
	return perform(runner{ctx: ctx, out: out, log: out, times: *times}, name, waves)
}

func choose(args []string) (string, []wave, error) {
	switch {
	case len(args) == 0:
		return "everyday", everyday, nil
	case args[0] == "slow" && len(args) == 1:
		return "slow", slow, nil
	case args[0] == "slow":
		args = args[1:]
	case strings.HasPrefix(args[0], "./"):
		return "packages", []wave{{limit: 1, parts: []part{{name: "packages", needs: database, database: true, run: func(r runner) error {
			return r.goTest(live, slices.Concat([]string{"-race", "-shuffle=on", "-count=1"}, args)...)
		}}}}}, nil
	}
	chosen := wave{limit: 1}
	for _, name := range args {
		found := false
		for _, w := range slices.Concat(everyday, slow, []wave{{parts: []part{endures}}}) {
			for _, p := range w.parts {
				if p.name == name && !found {
					chosen.parts, found = append(chosen.parts, p), true
				}
			}
		}
		if !found {
			return "", nil, fmt.Errorf("unknown part %q", name)
		}
	}
	return strings.Join(args, " "), []wave{chosen}, nil
}

// missing lists what the parts need and this machine lacks.
func missing(waves []wave) []string {
	var names []string
	for _, w := range waves {
		for _, p := range w.parts {
			for need := range strings.FieldsSeq(p.needs) {
				if !slices.ContainsFunc(strings.Split(need, "|"), installed) {
					names = append(names, need)
				}
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func installed(need string) bool {
	var err error
	if variable, ok := strings.CutPrefix(need, "$"); ok {
		_, err = os.Stat(references()[variable])
	} else {
		_, err = exec.LookPath(need)
	}
	return err == nil
}

// source identifies the code in this checkout. An edit or a commit during a run would mix
// two versions, and match the coverage with the wrong lines.
func (r runner) source() (revision, changes string, err error) {
	revision, revisionErr := r.read("git", "rev-parse", "HEAD")
	diff, diffErr := r.read("git", "diff", "HEAD")
	untracked, untrackedErr := r.untracked()
	return revision, diff + untracked, errors.Join(revisionErr, diffErr, untrackedErr)
}

func perform(r runner, name string, waves []wave) (err error) {
	entry := record{Started: time.Now().UTC(), Run: name, Times: r.times, Platform: runtime.GOOS + "/" + runtime.GOARCH, Go: runtime.Version(), Parts: map[string]int64{}, Packages: map[string]int64{}}
	revision, changes, err := r.source()
	if err != nil {
		return err
	}
	entry.Revision, entry.Dirty = revision, changes != ""
	if name == "slow" && entry.Dirty {
		return errors.New("the slow run is for committed code, and this checkout has changes")
	}
	// PostgreSQL's socket path has to be short.
	if r.tmp, err = os.MkdirTemp("/tmp", "grail-check-"); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(r.tmp)) }()
	if r.logs, err = os.MkdirTemp(os.Getenv("GRAIL_LOGS"), "grail-verify-"); err != nil {
		return err
	}
	r = r.with("GOMAXPROCS=3")
	if !strings.Contains(os.Getenv("GORACE"), "atexit_sleep_ms=") {
		r = r.with("GORACE=" + os.Getenv("GORACE") + " atexit_sleep_ms=0")
	}
	work := func(r runner) error {
		for _, w := range waves {
			r.wave(w, &entry)
		}
		return r.ctx.Err()
	}
	if slices.ContainsFunc(waves, func(w wave) bool { return slices.ContainsFunc(w.parts, func(p part) bool { return p.database }) }) {
		err = r.postgres(work)
	} else {
		err = work(r)
	}
	if after, edits, sourceErr := r.source(); sourceErr != nil || after != revision || edits != changes {
		err = errors.Join(err, sourceErr, errors.New("the source changed during the run"))
	}
	entry.MS = time.Since(entry.Started).Milliseconds()
	if err != nil {
		entry.Failed = append(entry.Failed, "run")
	}
	if historyErr := entry.save(); historyErr != nil {
		_, _ = fmt.Fprintln(r.out, "timing history:", historyErr)
	}
	elapsed := time.Since(entry.Started).Round(time.Second)
	if len(entry.Failed) > 0 {
		return errors.Join(err, fmt.Errorf("%s failed after %s: %s. Logs are in %s", name, elapsed, strings.Join(entry.Failed, ", "), r.logs))
	}
	state := ""
	if entry.Dirty {
		state = " with changes"
	}
	_, _ = fmt.Fprintf(r.out, "%s passed in %s on %s%s\n", name, elapsed, entry.Revision[:min(8, len(entry.Revision))], state)
	return os.RemoveAll(r.logs) //nolint:gosec // The folder this run just made.
}

func (r runner) wave(w wave, entry *record) {
	var mu sync.Mutex
	slots := make(chan struct{}, w.limit)
	var running sync.WaitGroup
	for _, p := range w.parts {
		slots <- struct{}{}
		if r.ctx.Err() != nil {
			break
		}
		running.Go(func() {
			defer func() { <-slots }()
			child := r
			child.packages = map[string]int64{}
			start := time.Now()
			err := child.part(p)
			mu.Lock()
			defer mu.Unlock()
			entry.Parts[p.name] = time.Since(start).Milliseconds()
			for name, ms := range child.packages {
				entry.Packages[p.name+" "+name] = ms
			}
			if err != nil {
				entry.Failed = append(entry.Failed, p.name)
			}
		})
	}
	running.Wait()
}

func (r runner) part(p part) error {
	start := time.Now()
	path := filepath.Join(r.logs, p.name+".log")
	log, err := os.Create(path) //nolint:gosec // The run's own log folder.
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(r.out, "start", p.name)
	r.log = log
	err = p.run(r)
	elapsed := time.Since(start).Round(100 * time.Millisecond)
	if err == nil {
		_, _ = fmt.Fprintf(r.out, "ok    %s %s\n", p.name, elapsed)
		return log.Close()
	}
	_, _ = fmt.Fprintln(log, err)
	err = errors.Join(err, log.Close())
	text, readErr := os.ReadFile(path) //nolint:gosec // The run's own log folder.
	lines := strings.Split(strings.TrimSpace(string(text)), "\n")
	_, _ = fmt.Fprintf(r.out, "FAIL  %s %s, all of it in %s\n%s\n", p.name, elapsed, path, strings.Join(lines[max(0, len(lines)-60):], "\n"))
	return errors.Join(err, readErr)
}

// postgres runs work with a fast, disposable PostgreSQL server.
func (r runner) postgres(work func(runner) error) (err error) {
	dir := filepath.Join(r.tmp, "data")
	log, err := os.Create(filepath.Join(r.logs, "postgres.log"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, log.Close()) }()
	server := r
	server.log = log
	if err = server.run("initdb", "--no-sync", "-D", dir, "-U", "grail", "-A", "trust", "-E", "UTF8", "--locale=C"); err != nil {
		return err
	}
	defer func() {
		if _, statErr := os.Stat(filepath.Join(dir, "postmaster.pid")); statErr == nil {
			var cancel context.CancelFunc
			server.ctx, cancel = context.WithTimeout(context.WithoutCancel(r.ctx), time.Minute)
			defer cancel()
			err = errors.Join(err, server.run("pg_ctl", "-D", dir, "-m", "immediate", "-w", "stop"))
		}
	}()
	options := "-k " + r.tmp + " -h '' -c fsync=off -c synchronous_commit=off -c full_page_writes=off -c autovacuum=off -c max_connections=500"
	if err = server.run("pg_ctl", "-D", dir, "-l", filepath.Join(r.logs, "server.log"), "-o", options, "-w", "start"); err != nil {
		return err
	}
	return work(r.with("GRAIL_TEST_EPHEMERAL=1", "GRAIL_TEST_URL=postgres://grail@/postgres?host="+r.tmp+"&sslmode=disable"))
}
