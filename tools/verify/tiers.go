package main

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/tools/crap"
	"github.com/mbriggs/grail/tools/testlog"
)

// Composite tiers report their own child slices. Standalone commands get
// one result from plan, even if they use parallel workers internally.
type sliceSpec struct {
	run       func(runner) error
	database  bool
	composite bool
	heartbeat bool
}

var commands = map[string]sliceSpec{
	"fast":           {run: fast, database: true},
	"full":           {run: full, database: true, composite: true, heartbeat: true},
	"deep":           {run: deep, database: true, composite: true, heartbeat: true},
	"release":        {run: release, composite: true, heartbeat: true},
	"discovery":      {run: discovery, composite: true, heartbeat: true},
	"postgres":       {run: postgres, composite: true, heartbeat: true},
	"soak":           {run: soak, composite: true, heartbeat: true},
	"coverage":       {run: coverageGate, database: true, heartbeat: true},
	"report":         {run: func(r runner) error { return coverage(r) }, database: true, heartbeat: true},
	"static":         {run: static, database: true},
	"cross":          {run: cross},
	"smoke":          {run: smoke, database: true},
	"compile-100":    {run: compile100, heartbeat: true},
	"bench":          {run: bench, database: true, heartbeat: true},
	"controls":       {run: controls, database: true, heartbeat: true},
	"browsers":       {run: browsers, database: true, heartbeat: true},
	"external":       {run: external, database: true, heartbeat: true},
	"guides":         {run: guides, database: true, heartbeat: true},
	"formal":         {run: formal, database: true},
	"upgrade":        {run: upgrade, database: true},
	"drivers":        {run: drivers},
	"fuzz":           {run: fuzz},
	"deep-fuzz":      {run: deepFuzz, heartbeat: true},
	"discovery-fuzz": {run: discoveryFuzz, heartbeat: true},
	"schedules":      {run: schedules, heartbeat: true},
	"cold":           {run: cold, heartbeat: true},
	"linux-setup":    {run: prepareLinux},
	"soak-race":      {run: soakVariant("soak-race"), heartbeat: true},
	"soak-norace":    {run: soakVariant("soak-norace"), heartbeat: true},
	"durable":        {run: durable},
}

func (r runner) dispatch(mode string, args []string) error {
	spec, ok := commands[mode]
	if !ok {
		return fmt.Errorf("unknown verification slice %q", mode)
	}
	if len(args) > 0 {
		if mode != "report" || len(args) != 1 || args[0] != "--zero-cov" {
			return fmt.Errorf("unexpected arguments %q", args)
		}
		spec.run = func(r runner) error { return coverage(r, args...) }
	}
	if spec.database {
		return r.database(spec.run)
	}
	return spec.run(r)
}

func coverage(r runner, flags ...string) error {
	before, err := crap.SourceHashes()
	if err != nil {
		return err
	}
	result := scoreCoverage(r, flags...)
	after, err := crap.SourceHashes()
	if err != nil {
		return errors.Join(err, result)
	}
	for name, hash := range before {
		if current, ok := after[name]; !ok || current != hash {
			return errors.Join(sourceChanged(name), result)
		}
		delete(after, name)
	}
	for name := range after {
		return errors.Join(sourceChanged(name), result)
	}
	return result
}

func sourceChanged(name string) error {
	return fmt.Errorf("source changed during coverage: %s. Rerun in a stable worktree", name)
}

// coverageLoad returns how many packages, and tests in each, run at once. On a
// four-core CI host, six packages of four tests pushed cmd/grail past its
// timeout and let a job's claim expire.
func coverageLoad(cpus int) (packages, tests int) {
	return min(6, max(2, cpus)), min(4, max(1, cpus/2))
}

func scoreCoverage(r runner, flags ...string) error {
	r = r.with("GOMAXPROCS=" + setting("GOMAXPROCS", "7"))
	profile := r.tmp + "/coverage"
	repeat := setting("GRAIL_REPEAT", "1")
	packages, tests := coverageLoad(runtime.NumCPU())
	if err := r.events([]string{"-standalone", "-repeat", repeat}, "-count="+repeat, "-shuffle=on", "-race", "-timeout=20m", fmt.Sprintf("-parallel=%d", tests), fmt.Sprintf("-p=%d", packages), "-covermode=atomic", "-coverpkg="+all, "-coverprofile="+profile, all); err != nil {
		return err
	}
	return crap.Run(r.ctx, append(flags, "--include-nested", "--zero-baseline", "tools/crap/zero.txt", "--coverprofile", profile), r.out)
}

func coverageGate(r runner) error {
	// Tests can't bring these functions under the ceiling. Reject them first.
	if err := crap.CheckComplexity(r.out); err != nil {
		return err
	}
	return coverage(r, "--fail-above", "--strict-allow")
}

func full(r runner) error {
	mods, err := filepath.Glob("examples/*/go.mod")
	if err != nil {
		return err
	}
	for _, mod := range append(mods, "go.mod") {
		for _, args := range [][]string{{"tidy", "-diff"}, {"verify"}} {
			if err := r.with("GOWORK=off").setup("go", append([]string{"-C", filepath.Dir(mod), "mod"}, args...)...); err != nil {
				return err
			}
		}
	}
	return r.parallel(2, []task{
		{"coverage", coverageGate},
		{"static", static}, {"fuzz", fuzz}, {"cross", cross}, {"smoke", smoke},
	})
}

func static(r runner) error {
	paths := []string{"./...", "./examples/campfire/...", "./examples/guides/...", "./examples/store/...", "./examples/sqlite/..."}
	checks := []struct {
		label string
		args  []string
	}{
		{"go vet", []string{"go", "vet", all}},
		{"starter lint", []string{"go", "test", "-count=1", "-tags=starterlint", "-run=^TestStarterLint$", "./cmd/grail"}},
		{"grail fmt", []string{"go", "run", "./cmd/grail", "fmt", "--check", "."}},
		{"grail lint", []string{"go", "run", "./cmd/grail", "lint", "."}},
		{"golangci-lint", append([]string{"golangci-lint", "run", "--allow-serial-runners", "--timeout=10m"}, paths...)},
		{"golangci-lint tagged", []string{"golangci-lint", "run", "--allow-serial-runners", "--timeout=10m", "--build-tags=soak,editloop,pooltest,starterlint", "./internal/testcases", "./examples/campfire/web", "./examples/store/web", "./cmd/grail", "./record/pg"}},
		{"govulncheck", append([]string{"govulncheck"}, paths...)},
	}
	var failures []error
	times := make(map[string]int64, len(checks))
	if r.detail != nil {
		r.detail.CheckMS = times
	}
	for _, check := range checks {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(r.out, "--- %s ---\n", check.label)
		start := time.Now()
		if err := r.run(check.args[0], check.args[1:]...); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", check.label, err))
		}
		times[check.label] = time.Since(start).Milliseconds()
	}
	return errors.Join(failures...)
}

func cross(r runner) error {
	for _, target := range [][]string{{"GOOS=linux", "GOARCH=386"}, {"GOOS=windows", "GOARCH=amd64"}} {
		if err := r.with(target...).run("go", "build", all); err != nil {
			return err
		}
	}
	return nil
}

func smoke(r runner) error {
	pkgs, err := r.declaring("Benchmark")
	if err != nil {
		return err
	}
	return r.run("go", append([]string{"test", "-run=^$", "-bench=.", "-benchmem", "-benchtime=1x", "-count=1"}, pkgs...)...)
}

// declaring lists packages whose test files declare a function with the given
// prefix under the active build tags. Linking the other test binaries takes
// longer than running the matching ones.
func (r runner) declaring(prefix string) ([]string, error) {
	const files = `{{range .TestGoFiles}}{{$.ImportPath}}{{"\t"}}{{$.Dir}}/{{.}}{{"\n"}}{{end}}{{range .XTestGoFiles}}{{$.ImportPath}}{{"\t"}}{{$.Dir}}/{{.}}{{"\n"}}{{end}}`
	raw, err := r.command("go", "list", "-f="+files, all).Output()
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for line := range strings.Lines(string(raw)) {
		pkg, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || slices.Contains(pkgs, pkg) {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(file.Decls, func(d ast.Decl) bool {
			fn, ok := d.(*ast.FuncDecl)
			return ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, prefix)
		}) {
			pkgs = append(pkgs, pkg)
		}
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("no packages declare %s functions", prefix)
	}
	return pkgs, nil
}

func drivers(r runner) error {
	const dir = "record/sqlite/testdata/drivers"
	r = r.with("GOWORK=off")
	if err := r.run("go", "-C", dir, "mod", "verify"); err != nil {
		return err
	}
	return r.check(r.command("go", "-C", dir, "test", "-json", "-race", "-mod=readonly", "-count=1", "."), []string{"-no-skips", "-require", prefix + dir + ".TestDriversModernc " + prefix + dir + ".TestDriversNcruces"})
}

func fuzz(r runner) error { return fuzzTime(r, setting("GRAIL_FUZZTIME", "5s")) }
func fuzzTime(r runner, duration string) error {
	jobs, err := strconv.Atoi(setting("GRAIL_FUZZ_JOBS", strconv.Itoa(cmp.Or(r.fuzzJobs, 6))))
	if err != nil {
		return err
	}
	if err = r.run("go", "test", "-count=1", "-run=^TestVerificationContracts$", "./tools/testlog"); err != nil {
		return err
	}
	pkgs, err := r.declaring("Fuzz")
	if err != nil {
		return err
	}
	raw, err := r.command("go", append([]string{"test", "-json", "-list=^Fuzz"}, pkgs...)...).Output()
	if err != nil {
		return err
	}
	var list bytes.Buffer
	if testlog.Run([]string{"-list-fuzz"}, bytes.NewReader(raw), &list, r.out) != 0 {
		return errors.New("invalid fuzz list")
	}
	cache, err := r.command("go", "env", "GOCACHE").Output()
	if err != nil {
		return err
	}
	var tasks []task
	for _, target := range replayOrder(filepath.Join(strings.TrimSpace(string(cache)), "fuzz"), strings.Fields(strings.ReplaceAll(list.String(), "\t", "/"))) {
		pkg, name := path.Split(target)
		pkg = strings.TrimSuffix(pkg, "/")
		tasks = append(tasks, task{pkg + "." + name, func(r runner) error {
			return fuzzTarget(r, pkg, name, duration)
		}})
	}
	return r.parallel(jobs, tasks)
}

// replayOrder starts targets with the most cached inputs first. They can use
// a short budget on replay and need a one-minute retry, which would otherwise
// run alone after the other targets finish.
func replayOrder(cache string, targets []string) []string {
	inputs := make(map[string]int, len(targets))
	for _, target := range targets {
		// A target without a cache directory has nothing extra to replay.
		entries, _ := os.ReadDir(filepath.Join(cache, filepath.FromSlash(target)))
		inputs[target] = len(entries)
	}
	slices.SortStableFunc(targets, func(a, b string) int { return cmp.Compare(inputs[b], inputs[a]) })
	return targets
}

func references(r runner) runner {
	// Firefox on macOS can load metadata but stall playback when its
	// executable is reached through the /tmp symlink.
	if dir := os.Getenv("PLAYWRIGHT_BROWSERS_PATH"); filepath.IsAbs(dir) {
		if canonical, err := filepath.EvalSymlinks(dir); err == nil {
			r = r.with("PLAYWRIGHT_BROWSERS_PATH=" + canonical)
		}
	}
	for k, v := range map[string]string{"GRAIL_RAILS_ROOT": "../rails", "GRAIL_SOLID_QUEUE_ROOT": "../solid_queue", "GRAIL_SOLID_CACHE_ROOT": "../solid_cache", "GRAIL_SOLID_CABLE_ROOT": "../solid_cable", "GRAIL_ACTIVE_SUPPORT_LIB": setting("GRAIL_RAILS_ROOT", "../rails") + "/activesupport/lib"} {
		path, err := filepath.Abs(setting(k, v))
		if err == nil {
			r = r.with(k + "=" + path)
		}
	}
	return r
}

func browsers(r runner) error {
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		return errors.New("set GRAIL_PLAYWRIGHT")
	}
	if info, err := os.Stat(os.Getenv("GRAIL_AXE")); err != nil || info.Size() == 0 { //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
		return errors.New("set GRAIL_AXE to axe.min.js")
	}
	var tests, pkgs []string
	seen := map[string]bool{}
	labels, err := testlog.Browsers()
	if err != nil {
		return err
	}
	for _, label := range labels {
		pkg, test, _ := strings.Cut(label, ".")
		tests = append(tests, test)
		if !seen[pkg] {
			pkgs = append(pkgs, "./"+pkg)
			seen[pkg] = true
		}
	}
	var failures []error
	for _, engine := range strings.Split(setting("GRAIL_BROWSER_ENGINE", "chromium,firefox,webkit"), ",") {
		switch engine {
		case "chromium", "firefox", "webkit":
		default:
			return fmt.Errorf("invalid browser %s", engine)
		}
		_, _ = fmt.Fprintf(r.out, "--- %s ---\n", engine)
		args := []string{"-race", "-p=1", "-count=1", "-shuffle=on", "-timeout=10m", "-run=^(" + strings.Join(tests, "|") + ")$"}
		if err := browserTests(references(r).with("GRAIL_BROWSER_ENGINE="+engine, "ONCE_MEDIA_BROWSER="), []string{"-browsers"}, append(args, pkgs...)); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", engine, err))
		}
	}
	return errors.Join(failures...)
}

func browserTests(r runner, check, args []string) (err error) {
	server := r.command("node", "tools/verify/browser.mjs")
	control, err := server.StdinPipe()
	if err != nil {
		return err
	}
	ready, err := server.StdoutPipe()
	if err != nil {
		return err
	}
	if err = server.Start(); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, control.Close(), server.Wait()) }()
	endpoint, err := bufio.NewReader(ready).ReadString('\n')
	if err != nil {
		return fmt.Errorf("browser startup: %w", err)
	}
	ws, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || ws.Scheme != "ws" || ws.Hostname() == "" {
		return errors.New("invalid browser endpoint")
	}
	return r.with("GRAIL_BROWSER_WS="+ws.String()).events(check, args...)
}

func external(r runner) error {
	args := []string{"-race", "-shuffle=on", "-timeout=20m", "-count=1"}
	r = references(r)
	check := []string{"-standalone", "-external"}
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		return r.events(check, append(args, "-skip=^Test(Browser|LiveBrowsers)", all)...)
	}
	return browserTests(r.with("GRAIL_BROWSER_ENGINE=chromium", "ONCE_MEDIA_BROWSER="), check, append(args, all))
}

// Run every command and edit in the guides as a reader would. A Rails
// checkout stays optional here, so don't assume the usual sibling directory.
func guides(r runner) error {
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		return errors.New("set GRAIL_PLAYWRIGHT")
	}
	return r.events([]string{"-no-skips", "-require", prefix + "tools/verify.TestBrowserTutorial"}, "-count=1", "-timeout=45m", "-run=^TestBrowserTutorial$", "./tools/verify")
}

func soak(r runner) error {
	if os.Getenv("GRAIL_VERIFY_LINUX") == "1" {
		if err := buildLinux(r); err != nil {
			return err
		}
		return r.parallel(2, linuxSoaks(setting("GRAIL_SOAK", "15m")))
	}
	return r.database(func(r runner) error { return r.parallel(2, []task{soakTask("true"), soakTask("false")}) })
}

func soakTask(race string) task {
	name := "soak-norace"
	if race == "true" {
		name = "soak-race"
	}
	return task{name, func(r runner) error {
		budget := setting("GRAIL_SOAK", "15m")
		timeout, err := testTimeout(budget)
		if err != nil {
			return err
		}
		r = r.with("GRAIL_SOAK=" + budget)
		if err := r.events([]string{"-no-skips", "-require", prefix + "internal/testcases.TestSoakRound"}, "-tags=soak", "-race="+race, "-count=1", "-run=^TestSoakRound$", "./internal/testcases"); err != nil {
			return err
		}
		return r.events([]string{"-no-skips", "-require", prefix + "examples/campfire/web.TestSoak " + prefix + "examples/store/web.TestSoak"}, "-race="+race, "-tags=soak", "-count=1", timeout, "-run=^TestSoak$", "./examples/campfire/web", "./examples/store/web")
	}}
}

// Go includes the local cache in warmup. A busy machine can spend the
// entire smoke interval replaying it. Retry only a successful seed-only run.
func fuzzTarget(r runner, pkg, name, duration string) error {
	for attempt := 0; ; attempt++ {
		timeout, err := testTimeout(duration)
		if err != nil {
			return err
		}
		raw, err := r.with("GOMAXPROCS=2").command("go", "test", pkg, "-run=^$", "-fuzz=^"+name+"$", "-fuzztime="+duration, minimizeBudget(duration), timeout, "-parallel="+setting("GRAIL_FUZZ_PARALLEL", "1")).Output()
		if err == nil {
			if testlog.Run([]string{"-fuzz-count"}, bytes.NewReader(raw), r.out, r.out) == 0 {
				if r.metrics != "" {
					return recordFuzz(r.metrics, pkg, name, raw)
				}
				return nil
			}
			if extra := warmupBudget(duration, raw); attempt == 0 && extra != "" {
				duration = extra
				continue
			}
			err = errors.New("no confirmed mutations")
		}
		_, _ = r.out.Write(raw)
		return err
	}
}

// Go spends up to a minute minimizing each interesting input, during which it
// makes no new mutations. Short runs would spend their whole budget there.
func minimizeBudget(duration string) string {
	if d, err := time.ParseDuration(duration); err == nil && d < time.Minute {
		return "-fuzzminimizetime=1x"
	}
	return "-fuzzminimizetime=60s"
}

func warmupBudget(duration string, raw []byte) string {
	d, err := time.ParseDuration(duration)
	if err != nil || d >= time.Minute || !bytes.Contains(raw, []byte("gathering baseline coverage:")) {
		return ""
	}
	if !bytes.Contains(raw, []byte("execs:")) {
		return "1m"
	}
	if duration == "5s" {
		return "20s"
	}
	return ""
}
