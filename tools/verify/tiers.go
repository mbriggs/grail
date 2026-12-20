package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/tools/crap"
	"github.com/mbriggs/grail/tools/testlog"
)

func (r runner) dispatch(mode string, args []string) error {
	if len(args) > 0 && !(mode == "report" && len(args) == 1 && args[0] == "--zero-cov") {
		return fmt.Errorf("unexpected arguments %q", args)
	}
	direct := map[string]func(runner) error{"discovery": discovery, "discovery-fuzz": discoveryFuzz, "schedules": schedules, "cold": cold, "deep-fuzz": deepFuzz, "linux-setup": prepareLinux, "soak-race": soakVariant("soak-race"), "soak-norace": soakVariant("soak-norace"), "durable": durable, "fuzz": fuzz, "drivers": drivers, "release": release, "postgres": postgres}
	if work := direct[mode]; work != nil {
		return work(r)
	}
	if mode == "soak" && os.Getenv("GRAIL_VERIFY_LINUX") == "1" {
		if err := buildLinux(r); err != nil {
			return err
		}
		return r.parallel(2, linuxSoaks(setting("GRAIL_SOAK", "15m")))
	}
	if mode == "report" {
		return r.database(func(r runner) error { return coverage(r, args...) })
	}
	work := map[string]func(runner) error{"static": static, "coverage": coverageGate, "cross": cross, "sqlite": sqlite, "smoke": smoke, "compile-100": compile100, "fast": fast, "full": full, "deep": deep, "controls": controls, "browsers": browsers, "external": external, "soak": soak, "formal": formal, "upgrade": upgrade, "bench": bench}
	if work[mode] == nil {
		return fmt.Errorf("unknown verification slice %q", mode)
	}
	return r.database(work[mode])
}

func coverage(r runner, flags ...string) error {
	r = r.with("GOMAXPROCS=" + setting("GOMAXPROCS", "7"))
	profile := r.tmp + "/coverage"
	repeat := setting("GRAIL_REPEAT", "1")
	if err := r.events([]string{"-standalone", "-repeat", repeat}, "-count="+repeat, "-shuffle=on", "-race", "-timeout=20m", "-parallel=6", "-p=10", "-covermode=atomic", "-coverpkg="+all, "-coverprofile="+profile, all); err != nil {
		return err
	}
	return crap.Run(r.ctx, append(flags, "--include-nested", "--zero-baseline", "tools/crap/zero.txt", "--coverprofile", profile), r.out)
}

func coverageGate(r runner) error {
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
	return r.parallel(3, []task{
		{"coverage", coverageGate},
		{"static", static}, {"sqlite", sqlite}, {"fuzz", fuzz}, {"cross", cross}, {"smoke", smoke},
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
		{"golangci-lint tagged", append([]string{"golangci-lint", "run", "--allow-serial-runners", "--timeout=10m", "--build-tags=soak,editloop,pooltest,starterlint"}, paths...)},
		{"govulncheck", append([]string{"govulncheck"}, paths...)},
	}
	var failures []error
	for _, check := range checks {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(r.out, "--- %s ---\n", check.label)
		if err := r.run(check.args[0], check.args[1:]...); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", check.label, err))
		}
	}
	return errors.Join(failures...)
}

func sqlite(r runner) error {
	b, err := r.command("go", "list", "-tags=grail_sqlite", all).Output()
	if err != nil {
		return err
	}
	var pkgs []string
	for _, p := range strings.Fields(string(b)) {
		name := strings.TrimPrefix(p, prefix)
		if strings.HasPrefix(name, "examples/store") {
			continue
		}
		if name == "cmd/grail" {
			continue
		}
		pkgs = append(pkgs, "./"+name)
	}
	if len(pkgs) == 0 {
		return errors.New("no SQLite packages")
	}
	if err := r.events(nil, append([]string{"-count=1", "-tags=grail_sqlite"}, pkgs...)...); err != nil {
		return err
	}
	// The default build checks unused declarations. SQLite omits callers of shared job helpers.
	return r.run("golangci-lint", append([]string{"run", "--allow-serial-runners", "--timeout=10m", "--disable=unused", "--build-tags=grail_sqlite"}, pkgs...)...)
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
	return r.run("go", "test", "-run=^$", "-bench=.", "-benchmem", "-benchtime=1x", "-count=1", all)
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
	workers := "6"
	if r.longFuzz {
		workers = "4"
	}
	jobs, err := strconv.Atoi(setting("GRAIL_FUZZ_JOBS", workers))
	if err != nil {
		return err
	}
	if err = r.run("go", "test", "-count=1", "-run=^TestVerificationContracts$", "./tools/testlog"); err != nil {
		return err
	}
	raw, err := r.command("go", "test", "-json", "-list=^Fuzz", all).Output()
	if err != nil {
		return err
	}
	var list bytes.Buffer
	if testlog.Run([]string{"-list-fuzz"}, bytes.NewReader(raw), &list, r.out) != 0 {
		return errors.New("invalid fuzz list")
	}
	var tasks []task
	for line := range strings.Lines(list.String()) {
		pkg, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		tasks = append(tasks, task{pkg + "." + name, func(r runner) error {
			return fuzzTarget(r, pkg, name, duration)
		}})
	}
	return r.parallel(jobs, tasks)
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
	for _, label := range testlog.Browsers() {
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
		if err := references(r).with("GRAIL_BROWSER_ENGINE="+engine, "ONCE_MEDIA_BROWSER="+engine).events([]string{"-browsers"}, append([]string{"-race", "-p=1", "-count=1", "-shuffle=on", "-timeout=10m", "-run=^(" + strings.Join(tests, "|") + ")$"}, pkgs...)...); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", engine, err))
		}
	}
	return errors.Join(failures...)
}

func external(r runner) error {
	args := []string{"-race", "-shuffle=on", "-timeout=20m", "-count=1"}
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		args = append(args, "-skip=^Test(Browser|LiveBrowsers)")
	}
	return references(r).events([]string{"-standalone", "-external"}, append(args, all)...)
}

func soak(r runner) error {
	return r.parallel(2, []task{soakTask("true"), soakTask("false")})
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
		raw, err := r.with("GOMAXPROCS=2").command("go", "test", pkg, "-run=^$", "-fuzz=^"+name+"$", "-fuzztime="+duration, timeout, "-parallel="+setting("GRAIL_FUZZ_PARALLEL", "1")).Output()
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
