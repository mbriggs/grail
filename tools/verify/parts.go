package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbriggs/grail/tools/crap"
)

const (
	module   = "github.com/mbriggs/grail"
	all      = module + "/..."
	database = "initdb pg_ctl psql ffmpeg ffprobe"
	browser  = "node $GRAIL_PLAYWRIGHT $GRAIL_AXE "
	rails    = "bundle $GRAIL_RAILS_ROOT $GRAIL_ACTIVE_SUPPORT_LIB $GRAIL_SOLID_QUEUE_ROOT $GRAIL_SOLID_CACHE_ROOT $GRAIL_SOLID_CABLE_ROOT "
)

// Before each commit. These need no network, container, browser or Ruby.
var everyday = []wave{{limit: 2, parts: []part{
	{name: "tests", run: tests, needs: database, database: true},
	{name: "lint", run: lint, needs: database + " golangci-lint", database: true},
	{name: "drivers", run: drivers},
	{name: "upgrade", run: upgrade, needs: "tar", database: true},
	{name: "32-bit", run: func(r runner) error { return r.with("GOOS=linux", "GOARCH=386").run("go", "build", all) }},
}}}

// On the committed code, before applications take it. The first parts have time limits or
// need the processor for themselves.
var slow = []wave{
	{limit: 1, parts: []part{
		{name: "removed", run: removed},
		{name: "vulnerabilities", run: func(r runner) error { return r.run("govulncheck", modules()...) }, needs: "govulncheck"},
		{name: "edits", run: edits, needs: database, database: true},
	}},
	{limit: 4, parts: []part{
		linuxPart(runtime.GOOS),
		{name: "guides", run: guides, needs: database + " " + browser, database: true},
		{name: "rails", run: railsTests, needs: database + " " + rails, database: true},
		{name: "chromium", run: browserTests("chromium", "^TestBrowser"), needs: database + " " + rails + browser, database: true},
		{name: "firefox", run: browserTests("firefox", "^TestBrowsers"), needs: database + " " + rails + browser, database: true},
		{name: "webkit", run: browserTests("webkit", "^TestBrowsers"), needs: database + " " + rails + browser, database: true},
	}},
	{limit: 2, parts: []part{
		{name: "fuzz", run: fuzz},
		{name: "postgres", run: durable, needs: "psql docker|podman"},
	}},
	// This one measures, so nothing else may run.
	{limit: 1, parts: []part{
		{name: "load", run: load, needs: database + " docker|podman", database: true},
	}},
}

// references are the checkouts and tools that live tests compare Grail with.
func references() map[string]string {
	set := func(name, fallback string) string {
		path := os.Getenv(name)
		if path == "" {
			path = fallback
		}
		if path != "" {
			path, _ = filepath.Abs(path)
		}
		return path
	}
	found := map[string]string{"GRAIL_PLAYWRIGHT": set("GRAIL_PLAYWRIGHT", "")}
	for _, name := range []string{"rails", "solid_queue", "solid_cache", "solid_cable"} {
		variable := "GRAIL_" + strings.ToUpper(name) + "_ROOT"
		found[variable] = set(variable, "../"+name)
	}
	found["GRAIL_ACTIVE_SUPPORT_LIB"] = set("GRAIL_ACTIVE_SUPPORT_LIB", found["GRAIL_RAILS_ROOT"]+"/activesupport/lib")
	found["GRAIL_AXE"] = set("GRAIL_AXE", filepath.Join(filepath.Dir(found["GRAIL_PLAYWRIGHT"]), "axe-core/axe.min.js"))
	return found
}

func (r runner) withReferences() runner {
	for name, path := range references() {
		r = r.with(name + "=" + path)
	}
	return r.with("ONCE_MEDIA_BROWSER=")
}

func (r runner) withoutReferences() runner {
	for name := range references() {
		r = r.with(name + "=")
	}
	return r
}

func modules() []string {
	return []string{"./...", "./examples/campfire/...", "./examples/guides/...", "./examples/store/...", "./examples/sqlite/..."}
}

// untracked lists files that pass here and are missing for everybody else.
func (r runner) untracked() (string, error) {
	return r.read("git", "ls-files", "--others", "--exclude-standard", "--", ":!docs")
}

// uninstrumented packages run without the race detector, which makes them several times slower.
// SQLite is C translated to Go, with its own locking. The detector still watches the driver and
// everything that calls these packages.
var uninstrumented = []string{"modernc.org/sqlite/lib", "modernc.org/libc/...", "golang.org/x/crypto/..."}

// longest are the packages that take the longest. The run ends sooner if they start first.
var longest = []string{module + "/cmd/grail", module + "/job", module + "/examples/campfire/web", module + "/examples/campfire/chat"}

// tests runs every test once and scores each function with the coverage.
func tests(r runner) error {
	profile := filepath.Join(r.tmp, "coverage")
	args := []string{"-race", "-shuffle=on", "-count=1", "-timeout=20m",
		fmt.Sprintf("-p=%d", min(9, max(2, runtime.NumCPU()/2))), fmt.Sprintf("-parallel=%d", min(6, max(1, runtime.NumCPU()/2))),
		"-covermode=atomic", "-coverpkg=" + all, "-coverprofile=" + profile}
	for _, pkg := range uninstrumented {
		args = append(args, "-gcflags="+pkg+"=-race=false")
	}
	args = append(append(args, longest...), all)
	if err := r.withoutReferences().with("GOMAXPROCS=7").goTest(live, args...); err != nil {
		return err
	}
	return crap.Check(r.log, os.DirFS("."), module, profile)
}

func lint(r runner) error {
	var failures []error
	untracked, err := r.untracked()
	if untracked != "" {
		err = fmt.Errorf("these files aren't in Git:\n%s", untracked)
	}
	failures = append(failures, err)
	mods, err := filepath.Glob("examples/*/go.mod")
	failures = append(failures, err)
	for _, mod := range append(mods, "go.mod") {
		failures = append(failures, r.with("GOWORK=off").run("go", "-C", filepath.Dir(mod), "mod", "tidy", "-diff"))
		failures = append(failures, r.with("GOWORK=off").run("go", "-C", filepath.Dir(mod), "mod", "verify"))
	}
	failures = append(failures, r.goTest(nil, "-count=1", "-tags=starterlint", "-run=^TestStarterLint$", "./cmd/grail"))
	for _, args := range [][]string{
		{"go", "run", "./cmd/grail", "fmt", "--check", "."},
		{"go", "run", "./cmd/grail", "lint", "."},
		append([]string{"golangci-lint", "run", "--allow-serial-runners", "--timeout=10m"}, modules()...),
		{"golangci-lint", "run", "--allow-serial-runners", "--timeout=10m", "--build-tags=soak,editloop,pooltest,starterlint", "./internal/testcases", "./examples/campfire/web", "./examples/store/web", "./cmd/grail", "./record/pg"},
	} {
		failures = append(failures, r.run(args[0], args[1:]...))
	}
	return errors.Join(failures...)
}

// drivers has its own module, so that the second SQLite driver stays out of Grail's.
func drivers(r runner) error {
	r = r.with("GOWORK=off")
	if err := r.run("go", "-C", "record/sqlite/testdata/drivers", "mod", "verify"); err != nil {
		return err
	}
	return r.test(nil, "go", "-C", "record/sqlite/testdata/drivers", "test", "-json", "-race", "-count=1", ".")
}

// edits times how fast a generated shop shows a change.
func edits(r runner) error {
	return r.goTest(nil, "-tags=editloop", "-count=1", "-timeout=12m", "-run=^TestShopEditLoop$", "./cmd/grail")
}

// guides runs every command and edit in the guides, as a reader would.
func guides(r runner) error {
	return r.withReferences().goTest(nil, "-count=1", "-timeout=45m", "-run=^TestBrowserTutorial$", "./tools/verify")
}

func endurance(r runner) error {
	duration := time.Duration(r.times) * 15 * time.Minute
	return r.with("GRAIL_SOAK="+duration.String()).goTest(nil, "-tags=soak", "-count=1", "-timeout="+(duration+15*time.Minute).String(),
		"-run=^(TestSoakRound|TestSoak)$", "./internal/testcases", "./examples/campfire/web", "./examples/store/web")
}

func railsTests(r runner) error { return liveTests(r, "^Test(Rails|Solid)") }

func browserTests(engine, pattern string) func(runner) error {
	return func(r runner) error { return liveTests(r.with("GRAIL_BROWSER_ENGINE="+engine), pattern) }
}

func liveTests(r runner, pattern string) error {
	found, err := r.declared(pattern[1:])
	if err != nil {
		return err
	}
	gems, err := filepath.Abs("tools/reference/Gemfile")
	if err != nil {
		return err
	}
	var packages []string
	for _, id := range found {
		if id.Test != "TestBrowserTutorial" { // guides
			packages = append(packages, id.Package)
		}
	}
	slices.Sort(packages)
	args := []string{"exec", "go", "test", "-json", "-race", "-shuffle=on", "-count=1", "-p=1", "-timeout=20m", "-run=" + pattern, "-skip=^TestBrowserTutorial$"}
	return r.withReferences().with("BUNDLE_GEMFILE="+gems).test(nil, "bundle", append(args, slices.Compact(packages)...)...)
}

var declaration = regexp.MustCompile(`(?m)^(?:[^:\n]+:)?([^:\n]+)/[^/\n]+_test\.go:func (\w+)\(`)

// declared finds tests by the start of their name, in this checkout or in a commit.
func (r runner) declared(prefix string, commit ...string) ([]testID, error) {
	args := []string{"grep", "-E"}
	if len(commit) == 0 {
		args = append(args, "--untracked")
	}
	args = append(append(args, "^func "+prefix+`[A-Za-z0-9_]*\(`), commit...)
	out, err := r.read("git", append(args, "--", "*_test.go", ":!*/testdata/*")...)
	if err != nil {
		return nil, err
	}
	var found []testID
	for _, match := range declaration.FindAllStringSubmatch(out, -1) {
		found = append(found, testID{"./" + match[1], match[2]})
	}
	return found, nil
}

// removed prints the tests that are gone since the last batch that passed.
func removed(r runner) error {
	since := os.Getenv("GRAIL_SINCE")
	if since == "" {
		var err error
		if since, err = lastPassed(); err != nil {
			return err
		}
	}
	if since == "" {
		_, _ = fmt.Fprintln(r.out, "no slow run has passed here yet, so set GRAIL_SINCE to a commit to see which tests are gone")
		return nil
	}
	before, err := r.declared("(Test|Fuzz)[A-Z]", since)
	if err != nil {
		return err
	}
	now, err := r.declared("(Test|Fuzz)[A-Z]")
	if err != nil {
		return err
	}
	for _, id := range before {
		if slices.Contains(now, id) || id.Test == "TestMain" {
			continue
		}
		moved := ""
		if i := slices.IndexFunc(now, func(other testID) bool { return other.Test == id.Test && !slices.Contains(before, other) }); i >= 0 {
			moved = ", now in " + now[i].Package
		}
		_, _ = fmt.Fprintf(r.out, "gone since %s: %s %s%s\n", since[:min(8, len(since))], id.Package, id.Test, moved)
	}
	return nil
}

var newInputs = regexp.MustCompile(`execs: [1-9]`)

// fuzz gives each target a minute. The saved inputs also run as ordinary tests.
func fuzz(r runner) error {
	targets, err := r.declared("Fuzz")
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return errors.New("no fuzz targets")
	}
	duration := time.Duration(r.times) * time.Minute
	r = r.with("GOMAXPROCS=2")
	return atOnce(max(2, runtime.NumCPU()/2), targets, func(id testID) error {
		cmd := r.command("go", "test", id.Package, "-run=^$", "-fuzz=^"+id.Test+"$", "-fuzztime="+duration.String(), "-fuzzminimizetime=10s", "-timeout="+(duration+15*time.Minute).String(), "-parallel=1")
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w\n%s", path.Join(id.Package, id.Test), err, &out)
		}
		// Go also succeeds if the target isn't built, or if its saved inputs take all the time.
		if !newInputs.Match(out.Bytes()) {
			return fmt.Errorf("%s tried no new inputs\n%s", path.Join(id.Package, id.Test), &out)
		}
		return nil
	})
}

func atOnce[T any](limit int, items []T, work func(T) error) error {
	errs := make([]error, len(items))
	slots := make(chan struct{}, limit)
	var running sync.WaitGroup
	for i, item := range items {
		slots <- struct{}{}
		running.Go(func() {
			defer func() { <-slots }()
			errs[i] = work(item)
		})
	}
	running.Wait()
	return errors.Join(errs...)
}
