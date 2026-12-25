package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/tools/testlog"
)

func TestMain(m *testing.M) { os.Exit(testcases.Run(m, nil)) }
func TestParallel(t *testing.T) {
	r := runner{ctx: t.Context(), out: io.Discard}
	a, b := errors.New("a"), errors.New("b")
	err := r.parallel(2, []task{{"a", func(runner) error { return a }}, {"b", func(runner) error { return b }}})
	if !errors.Is(err, a) || !errors.Is(err, b) || r.parallel(1, nil) == nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) runner {
	t.Helper()
	bin := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin+"/go", "./testdata/command.go") //nolint:gosec // Fixed test helper built under t.TempDir.
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields("git docker node golangci-lint govulncheck initdb pg_ctl pgbouncer psql openssl python3 java") {
		if err := os.Link(bin+"/go", bin+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("XDG_STATE_HOME", bin)
	t.Setenv("GRAIL_VERIFY_HISTORY", bin+"/timings.jsonl")
	t.Setenv("GRAIL_VERIFY_INNER", "")
	t.Setenv("GRAIL_TEST_URL", "")
	t.Setenv("GRAIL_N1", "old")
	t.Setenv("GRAIL_N2", "prior")
	t.Setenv("GRAIL_PG_MAJOR", "15")
	t.Setenv("GRAIL_BROWSER_ENGINE", "chromium")
	t.Setenv("GRAIL_AXE", bin+"/go")
	t.Setenv("GRAIL_PLAYWRIGHT", bin)
	t.Setenv("GRAIL_REPEAT", "1")
	t.Setenv("EVENTS", bin+"/events")
	var events strings.Builder
	for pkg, names := range testlog.Suites() {
		for _, name := range names {
			for _, suffix := range []string{"/Postgres", "/SQLite", ""} {
				fmt.Fprintf(&events, "{\"Action\":\"pass\",\"Package\":%q,\"Test\":%q}\n", pkg, name+suffix)
			}
		}
	}
	for _, label := range strings.Fields("p.TestExample tools/verify.TestBrowserTutorial record/pg.TestTransactionPool cmd/grail.TestShopEditLoop internal/testcases.TestSoakRound examples/store/web.TestSoak examples/campfire/web.TestSoak record/sqlite/testdata/drivers.TestDriversModernc record/sqlite/testdata/drivers.TestDriversNcruces upgrade.TestUpgrade upgrade.TestPostgresUpgrade stores.TestPostgresUpgrade stores.TestPooledHistory") {
		pkg, test, _ := strings.Cut(label, ".")
		if pkg != "upgrade" && pkg != "stores" {
			pkg = prefix + pkg
		}
		fmt.Fprintf(&events, "{\"Action\":\"pass\",\"Package\":%q,\"Test\":%q}\n", pkg, test)
	}
	events.WriteString("{\"Action\":\"pass\",\"Package\":\"p\",\"Elapsed\":1.25}\n")
	if err := os.WriteFile(bin+"/events", []byte(events.String()), 0600); err != nil {
		t.Fatal(err)
	}
	// Discover the actual cross-browser obligations before switching to the
	// isolated command fixture, which has no source tree of its own.
	if labels, err := testlog.Browsers(); err != nil || len(labels) == 0 {
		t.Fatal("browser inventory", labels, err)
	}
	t.Chdir(t.TempDir())
	return runner{ctx: t.Context(), tmp: t.TempDir(), out: io.Discard}
}

func TestCoverageSourceChange(t *testing.T) {
	r := fixture(t)
	if err := os.WriteFile("go.mod", []byte("module example.org/demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("tools/crap", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("tools/crap/zero.txt", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.tmp+"/coverage", []byte("mode: atomic\nexample.org/demo/sample.go:2.10,2.14 1 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := coverageGate(r); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VERIFY_EDIT_SOURCE", "1")
	for _, fail := range []string{"0", "1"} {
		t.Setenv("VERIFY_BREAK_TRACE", fail)
		if err := os.WriteFile("sample.go", []byte("package sample\nfunc F() { }\n"), 0600); err != nil {
			t.Fatal(err)
		}
		err := coverageGate(r)
		if err == nil || !strings.Contains(err.Error(), "source changed during coverage: sample.go") {
			t.Fatal(err)
		}
	}
}

func TestSliceCommands(t *testing.T) {
	r := fixture(t)
	for _, work := range []task{{"static", static}, {"cross", cross}, {"fuzz", fuzz}, {"drivers", drivers}, {"soak", soak}, {"upgrade", upgrade}, {"postgres", postgres}, {"cold", cold}, {"bench", bench}, {"guides", guides}, {"pooled", durableTests}} {
		t.Run(work.name, func(t *testing.T) {
			if err := work.work(r); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := execute(t.Context(), nil, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := execute(t.Context(), []string{"release"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := r.dispatch("missing", nil); err == nil {
		t.Fatal("unknown command")
	}
	if err := r.dispatch("full", []string{"invalid"}); err == nil {
		t.Fatal("extra arguments")
	}
	for _, flags := range [][]string{nil, {"--zero-cov"}} {
		if err := r.dispatch("report", flags); err == nil || strings.Contains(err.Error(), "unexpected arguments") {
			t.Fatal("expected missing profile", err)
		}
	}
	if err := r.dispatch("browsers", nil); err == nil {
		t.Fatal("missing live browser events")
	}
	if err := r.dispatch("external", nil); err == nil {
		t.Fatal("missing live comparisons")
	}
	if err := r.dispatch("full", nil); err == nil {
		t.Fatal("missing coverage")
	}
}

func TestBrowserStartup(t *testing.T) {
	r := fixture(t)
	t.Setenv("VERIFY_BREAK_BROWSER", "1")
	for _, mode := range []string{"external", "browsers"} {
		if err := r.dispatch(mode, nil); err == nil || !strings.Contains(err.Error(), "invalid browser endpoint") {
			t.Errorf("%s: %v", mode, err)
		}
	}
	t.Setenv("GRAIL_PLAYWRIGHT", "")
	if err := guides(r); err == nil || !strings.Contains(err.Error(), "set GRAIL_PLAYWRIGHT") {
		t.Fatal(err)
	}
	if err := external(r); err == nil || !strings.Contains(err.Error(), "test event validation failed") {
		t.Fatal(err)
	}
}

func TestControlCommands(t *testing.T) {
	r := fixture(t)
	if err := os.MkdirAll("tools/mutations", 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"p/example.go": "original", "tools/mutations/cases.json": `[["p/example.go","p.TestExample","original","changed","bad state"]]`, "models/Replay.cfg": "CONSTANT Fault = \"healthy\""} {
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := controls(r); err != nil {
		t.Fatal(err)
	}
	if err := assertion([]byte(`{"Action":"fail","Test":"TestExample"}`), "TestExample", "bad state"); err == nil {
		t.Fatal("missing expected assertion")
	}
	if err := model(r, "jar", "models", "Replay"); err != nil {
		t.Fatal(err)
	}
	if err := cluster(r, "15", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("tools/testlog", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("tools/testlog/contracts.txt", []byte("job formal=Replay\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runModels(r, "jar"); err == nil {
		t.Fatal("incomplete model plan")
	}
	if err := os.WriteFile("tools/testlog/contracts.txt", []byte("p formal=Socket,Switch,Lease,Admission,Replay,Refresh,Retention\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runModels(r, "jar"); err == nil || !strings.Contains(err.Error(), "Socket") {
		t.Fatalf("missing model files: %v", err)
	}
	for _, path := range []string{"../invalid", "p", "p/example.go"} {
		if err := writeOverlay([5]string{path, "p.TestExample", "missing", "changed", "bad state"}, r.tmp); err == nil {
			t.Errorf("accepted stale control %s", path)
		}
	}
	if err := fuzzTarget(r, "p", "FuzzMissing", "5s"); err == nil {
		t.Fatal("seed-only run accepted")
	}
	t.Setenv("GRAIL_TLC", "models/Replay.cfg")
	if err := formal(r); err == nil {
		t.Fatal("untrusted jar")
	}
	t.Setenv("GRAIL_PG_MAJOR", "14")
	if err := durable(r); err == nil {
		t.Fatal("unsupported server")
	}
	if err := deep(r); err == nil || !strings.Contains(err.Error(), "formal") {
		t.Fatal(err)
	}
}

func TestReporting(t *testing.T) {
	_ = fixture(t)
	var stdout, stderr bytes.Buffer
	run := func(mode string, want bool) summary {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		err := execute(t.Context(), []string{mode}, &stdout, &stderr)
		var result summary
		if (err == nil) != want || strings.Count(stdout.String(), "\n") != 1 || json.Unmarshal(stdout.Bytes(), &result) != nil || result.Tier != mode || result.Passed != want || len(result.Slices) == 0 || result.Elapsed == "" {
			t.Fatalf("err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
		return result
	}
	good := run("fast", true)
	if good.LogDir != "" || good.Slices[0].Log != "" || strings.Contains(stdout.String(), `"log"`) || strings.Contains(stderr.String(), "setup chatter") || !strings.Contains(stderr.String(), "ok fast (") {
		t.Fatal(stdout.String(), stderr.String())
	}
	if good.Slices[0].PackageMS["p"] != 1250 {
		t.Fatal("lost go test package duration", good)
	}
	run("release", true)
	trace := stderr.String()
	for _, pair := range [][2]string{{"ok compile-100", "START soak-"}, {"ok soak-race", "START postgres-"}, {"ok soak-norace", "START postgres-"}, {"ok soak-race", "START cold"}, {"ok soak-norace", "START cold"}} {
		if !strings.Contains(trace, pair[0]) || strings.Index(trace, pair[0]) >= strings.Index(trace, pair[1]) {
			t.Fatal(trace)
		}
	}
	files, err := filepath.Glob("verification-*.json")
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	saved, err := os.ReadFile(files[0])
	if err != nil || !bytes.Equal(saved, stdout.Bytes()) {
		t.Fatal(err, string(saved))
	}
	t.Setenv("VERIFY_BREAK_STATIC", "1")
	failed := run("static", false)
	t.Cleanup(func() { _ = os.RemoveAll(failed.LogDir) })
	entry := failed.Slices[0]
	if !strings.HasPrefix(failed.LogDir, "/tmp/grail-verify-static-") || entry.Log != filepath.Join(failed.LogDir, "static.log") || entry.Rerun != "bin/verify static" || entry.Passed || entry.Name != "static" {
		t.Fatal(failed)
	}
	data, readErr := os.ReadFile(entry.Log)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, label := range []string{"go vet", "starter lint", "grail fmt", "grail lint", "golangci-lint tagged", "govulncheck"} {
		if _, timed := entry.CheckMS[label]; !timed || !strings.Contains(string(data), "--- "+label+" ---") {
			t.Error(label, string(data))
		}
	}
	if strings.Count(stderr.String(), "fixture failure go\n") != 1 || strings.Count(stderr.String(), "fixture failure govulncheck") != 1 || !strings.Contains(stderr.String(), `rerun="bin/verify static"`) {
		t.Fatal(stderr.String())
	}
}

func TestProgress(t *testing.T) {
	var stderr bytes.Buffer
	p := &progress{out: &stderr, tier: "deep", dir: t.TempDir()}
	stop := p.watch(t.Context())
	defer stop()
	now := time.Now()
	p.start("postgres-16", now)
	p.heartbeat(now.Add(3 * time.Minute))
	log := "GRAIL_SIM_SEED=12\n" + strings.Repeat("detail\n", 90) + "BenchmarkPassing 1 2 ns/op\nok  package\nGRAIL_SIM_SEED=98\n"
	if p.finish("postgres-16", now, log, errors.New("lost reply")) == nil {
		t.Fatal("ignored failure")
	}
	if strings.Count(stderr.String(), "detail") != 58 || strings.Contains(stderr.String(), "ok  package") || strings.Contains(stderr.String(), "BenchmarkPassing") || !strings.Contains(stderr.String(), "START postgres-16\n... running: postgres-16 (3m0s)") {
		t.Fatal(stderr.String())
	}
	if p.results[0].Rerun != "GRAIL_PG_MAJOR=16 GRAIL_SIM_SEED=98 GRAIL_SIM_RUNS=1 bin/verify postgres" {
		t.Fatal(p.results)
	}
	for _, tier := range []string{"deep", "release"} {
		if !strings.Contains(rerun("soak-race", tier, ""), "bin/verify soak-race") {
			t.Fatal(tier)
		}
	}
	t.Setenv("GRAIL_FUZZTIME", "")
	if rerun("fuzz", "deep", "") != "bin/verify deep-fuzz" {
		t.Fatal("wrong fuzz time")
	}
}

func TestLogCleanup(t *testing.T) {
	_ = fixture(t)
	p := &progress{tier: "fast", out: io.Discard}
	if err := p.run(t.Context(), []string{"fast"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := p.publish(time.Now(), io.Discard, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("passing logs retained", p.dir)
	}
	t.Setenv("GRAIL_REPEAT", "0")
	if err := p.run(t.Context(), []string{"fast"}, time.Now()); err == nil {
		t.Fatal("accepted zero repeats")
	}
	defer func() { _ = os.RemoveAll(p.dir) }()
	tmp := t.TempDir()
	if err := os.WriteFile(tmp+"/coverage", []byte("profile"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.keep(tmp); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.dir + "/coverage"); err != nil {
		t.Fatal(err)
	}
}

func TestTimingHistory(t *testing.T) {
	t.Setenv("GRAIL_VERIFY_HISTORY", "")
	t.Setenv("GRAIL_VERIFY_INNER", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", t.TempDir())
	path, pathErr := historyPath()
	if pathErr != nil || path != filepath.Join(os.Getenv("HOME"), ".local", "state", "grail", "verify.jsonl") {
		t.Fatal(path, pathErr)
	}
	start := time.Now().UTC()
	for _, passed := range []bool{true, false} {
		result := summary{Tier: "fast", Elapsed: "2.5s", Passed: passed, Slices: []sliceResult{{Name: "fast", Elapsed: "2s", Passed: passed}}}
		if err := recordTiming(start, result); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GRAIL_VERIFY_INNER", "1")
	if err := recordTiming(start, summary{}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path) //nolint:gosec // HOME points to a private test directory.
	if err != nil || bytes.Count(data, []byte("\n")) != 2 {
		t.Fatal(string(data), err)
	}
	for i, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var got timing
		if err := json.Unmarshal(line, &got); err != nil || got.Passed != (i == 0) || got.SliceMS["fast"] != 2000 || got.ElapsedMS != 2500 || !got.Started.Equal(start) || got.Slices[0].Elapsed != "2s" {
			t.Fatal(string(line), err)
		}
	}
}

func TestSoakReplay(t *testing.T) {
	r := fixture(t)
	t.Setenv("GRAIL_VERIFY_LINUX", "1")
	t.Setenv("GRAIL_SOAK", "5s")
	for _, cmd := range []string{"soak", "soak-race", "soak-norace"} {
		if err := r.dispatch(cmd, nil); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GRAIL_VERIFY_INNER", "1")
	if err := cold(r); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAIL_PG_MAJOR", "14")
	if err := postgres(r); err == nil {
		t.Fatal("empty PostgreSQL matrix")
	}
	if err := r.dispatch("soak-race", nil); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseWriteFailure(t *testing.T) {
	_ = fixture(t)
	now := time.Now().UTC()
	if err := os.Mkdir("verification-"+now.Format("2006-01-02")+".json", 0700); err != nil {
		t.Fatal(err)
	}
	p := &progress{dir: t.TempDir(), tier: "release", out: io.Discard}
	if err := p.publish(now, io.Discard, nil); err == nil {
		t.Fatal("expected write failure")
	}
	if _, err := os.Stat(filepath.Join(p.dir, "summary.log")); err != nil {
		t.Fatal(err)
	}
}

func TestFailureArtifacts(t *testing.T) {
	r := fixture(t)
	var diagnostics bytes.Buffer
	r.out = &diagnostics
	t.Setenv("VERIFY_BREAK_TRACE", "1")
	if err := observations(r, "model", r.tmp); err == nil || !strings.Contains(diagnostics.String(), "GRAIL_SIM_SEED=991") {
		t.Fatal(err, diagnostics.String())
	}
	t.Setenv("VERIFY_BREAK_CONTAINER", "1")
	if err := linux(r, "durable", "GRAIL_PG_MAJOR=17"); err == nil {
		t.Fatal("lost container failure")
	}
	p := progress{dir: t.TempDir()}
	if err := p.keep(r.tmp); err != nil {
		t.Fatal(err)
	}
	matches, err := filepath.Glob(filepath.Join(p.dir, "containers", "postgres-17", "server.log"))
	if err != nil || len(matches) != 1 {
		t.Fatal(matches, err)
	}
}
func TestStandaloneProgress(t *testing.T) {
	for _, tier := range []string{"full", "postgres", "soak", "browsers", "external", "soak-race", "soak-norace", "deep-fuzz", "cold", "coverage", "controls", "bench", "compile-100", "report"} {
		p := progress{tier: tier, out: io.Discard}
		stop := p.watch(t.Context())
		p.start(tier, time.Now())
		stop()
		if len(p.active) != 1 {
			t.Fatal(tier)
		}
	}
}

func TestDiscovery(t *testing.T) {
	_ = fixture(t)
	t.Setenv("GRAIL_SIM_SEED", "100")
	t.Setenv("GRAIL_SIM_RUNS", "19")
	t.Setenv("GRAIL_SOAK", "")
	t.Setenv("GRAIL_FUZZTIME", "")
	var out, diag bytes.Buffer
	if err := execute(t.Context(), []string{"discovery"}, &out, &diag); err != nil {
		t.Fatal(err, diag.String())
	}
	var got summary
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || !got.Passed || got.Metrics == "" || len(got.Slices) != 5 || !strings.Contains(diag.String(), "START schedules") {
		t.Fatal(err, out.String(), diag.String())
	}
	data, err := os.ReadFile(filepath.Join(got.Metrics, "p.FuzzOne.jsonl")) //nolint:gosec // Private fixture.
	if err != nil || string(data) != `{"target":"p.FuzzOne","elapsed":"5s","execs":20,"new_interesting":2,"corpus":3}`+"\n" {
		t.Fatal(err, string(data))
	}
	files, err := filepath.Glob(filepath.Join(got.Metrics, "*.Test*Schedule.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatal(err, files)
	}
	seen := map[int]bool{}
	for _, file := range files {
		line, readErr := os.ReadFile(file) //nolint:gosec // Private fixture.
		if readErr != nil {
			t.Fatal(readErr)
		}
		var batch struct {
			Seed   int  `json:"seed,string"`
			Runs   int  `json:"runs"`
			Passed bool `json:"passed"`
		}
		if err = json.Unmarshal(line, &batch); err != nil || !batch.Passed {
			t.Fatal(err, string(line))
		}
		for i := range batch.Runs {
			n := batch.Seed + i
			if n < 100 || n >= 119 || seen[n] {
				t.Fatal(n)
			}
			seen[n] = true
		}
	}
	if len(seen) != 19 {
		t.Fatal(seen)
	}
	t.Setenv("GRAIL_SIM_RUNS", "1")
	if err = execute(t.Context(), []string{"schedules"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	plan, err := schedulePlan()
	if err != nil || len(plan) != len(files) {
		t.Fatal(err, len(plan))
	}
	if rerun("schedules", "discovery", "GRAIL_SIM_SEED=12\nGRAIL_SIM_SEED=17") != "GRAIL_SIM_SEED=17 GRAIL_SIM_RUNS=1 bin/verify schedules" || rerun("soak-race", "discovery", "") != "GRAIL_VERIFY_LINUX=1 GRAIL_SOAK=6h bin/verify soak-race" || rerun("fuzz", "discovery", "") != "GRAIL_FUZZTIME=30m bin/verify discovery-fuzz" {
		t.Fatal("incorrect discovery replay")
	}
}

func TestDiscoveryBudgets(t *testing.T) {
	for _, budget := range []string{"-1h", "nonsense", "0"} {
		if _, err := testTimeout(budget); err == nil {
			t.Fatal(budget)
		}
	}
	if timeout, err := testTimeout("6h"); err != nil || timeout != "-timeout=6h15m0s" {
		t.Fatal(timeout, err)
	}
	t.Setenv("GRAIL_SIM_RUNS", "100000")
	t.Setenv("GRAIL_SIM_SEED", "18446744073709551615")
	if _, err := schedulePlan(); err == nil {
		t.Fatal("overflow")
	}
	t.Setenv("GRAIL_SIM_RUNS", "0")
	if _, err := schedulePlan(); err == nil {
		t.Fatal("zero runs")
	}
	if err := recordFuzz(t.TempDir(), "pkg", "FuzzExample", nil); err == nil {
		t.Fatal("empty samples")
	}
}

// The gate must reject a hopeless function before it pays for the tests.
func TestComplexityPrecedesCoverage(t *testing.T) {
	r := fixture(t)
	if err := os.WriteFile("busy.go", []byte("package sample\nfunc Busy(a bool) {"+strings.Repeat("if a {};", 15)+"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VERIFY_EDIT_SOURCE", "1")
	if err := coverageGate(r); err == nil || !strings.Contains(err.Error(), "exceed CRAP") {
		t.Fatal(err)
	}
	if _, err := os.Stat("sample.go"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("ran go before checking complexity", err)
	}
	if err := fast(r); err == nil || !strings.Contains(err.Error(), "exceed CRAP") {
		t.Fatal(err)
	}
}

func TestDeclaringPackages(t *testing.T) {
	r := fixture(t)
	for _, prefix := range []string{"Fuzz", "Benchmark"} {
		if pkgs, err := r.declaring(prefix); err != nil || len(pkgs) != 1 || pkgs[0] != "p" {
			t.Fatal(prefix, pkgs, err)
		}
	}
	// An empty selection must fail instead of testing the current directory.
	if pkgs, err := r.declaring("Missing"); err == nil {
		t.Fatal(pkgs)
	}
}

func TestReplayOrder(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	for target, inputs := range map[string]int{"example.org/z/FuzzLarge": 3, "example.org/a/FuzzSmall": 1} {
		dir := filepath.Join(cache, filepath.FromSlash(target))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for i := range inputs {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	got := replayOrder(cache, []string{"example.org/a/FuzzNew", "example.org/a/FuzzSmall", "example.org/b/FuzzNew", "example.org/z/FuzzLarge"})
	want := []string{"example.org/z/FuzzLarge", "example.org/a/FuzzSmall", "example.org/a/FuzzNew", "example.org/b/FuzzNew"}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestCoverageLoad(t *testing.T) {
	t.Parallel()
	for cpus, want := range map[int][2]int{1: {2, 1}, 2: {2, 1}, 4: {4, 2}, 8: {6, 4}, 18: {6, 4}} {
		if packages, tests := coverageLoad(cpus); [2]int{packages, tests} != want {
			t.Errorf("%d CPUs: %d packages of %d tests, want %v", cpus, packages, tests, want)
		}
	}
}

func TestMinimizeBudget(t *testing.T) {
	for duration, want := range map[string]string{"5s": "1x", "20s": "1x", "1m": "60s", "3m": "60s"} {
		if got := minimizeBudget(duration); got != "-fuzzminimizetime="+want {
			t.Error(duration, got)
		}
	}
}

func TestFuzzWarmup(t *testing.T) {
	baseline := []byte("fuzz: elapsed: 8s, gathering baseline coverage: 226/588 completed\nPASS\n")
	if warmupBudget("8s", baseline) != "1m" || warmupBudget("30m", baseline) != "" || warmupBudget("5s", baseline) != "1m" {
		t.Fatal("wrong seed replay budget")
	}
	seedOnly := []byte("fuzz: elapsed: 5s, gathering baseline coverage: 606/606 completed, now fuzzing with 1 workers\nfuzz: elapsed: 5s, execs: 606 (0/sec)\nPASS\n")
	if warmupBudget("5s", seedOnly) != "20s" {
		t.Fatal("missing short replay extension")
	}
	running := []byte(string(baseline) + "fuzz: elapsed: 8s, execs: 589 (50/sec), new interesting: 0 (total: 588)\n")
	if warmupBudget("8s", running) != "" || warmupBudget("8s", nil) != "" {
		t.Fatal("only extend a seed-only smoke run")
	}
}

func TestDiscoveryFailureDiagnostics(t *testing.T) {
	r := fixture(t)
	r.metrics = t.TempDir()
	t.Setenv("VERIFY_BREAK_CONTAINER", "1")
	if err := linux(r, "soak-race"); err == nil || err.Error() != "exit status 1" {
		t.Fatalf("unexpected container diagnostics: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.tmp, "containers", "soak-race", "server.log")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VERIFY_BREAK_FUZZ", "1")
	if err := fuzzTarget(r, "p", "FuzzOne", "1m"); err == nil || strings.Contains(err.Error(), "progress samples") {
		t.Fatal(err)
	}
	t.Setenv("GRAIL_FUZZTIME", "17s")
	if got := rerun("fuzz", "deep", ""); got != "GRAIL_FUZZTIME=17s bin/verify deep-fuzz" {
		t.Fatal(got)
	}
}

func TestHostSlot(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("GRAIL_VERIFY_INNER", "")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	release, err := hostSlot(ctx, "postgres", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	fast, err := hostSlot(ctx, "fast", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fast()
	wait, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	var log bytes.Buffer
	if _, err = hostSlot(wait, "full", &log); !errors.Is(err, context.DeadlineExceeded) || strings.Count(log.String(), "WAIT") != 1 {
		t.Fatal(log.String(), err)
	}
	release()
	next, err := hostSlot(ctx, "deep", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer next()
	t.Setenv("GRAIL_VERIFY_INNER", "1")
	inner, err := hostSlot(ctx, "durable", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	inner()
}

func TestWorkerAssertion(t *testing.T) {
	const stack = `{"Action":"output","Test":"TestWork","Output":"panic: accounting\ngithub.com/mbriggs/grail/internal/assert.That(...)\n"}
`
	const failure = `{"Action":"fail"}`
	if err := assertion([]byte(stack+failure), "TestWork", "panic: accounting"); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{stack, strings.Replace(stack, "TestWork", "TestOther", 1) + failure, strings.Replace(stack, "assert.That", "worker", 1) + failure} {
		if assertion([]byte(raw), "TestWork", "panic: accounting") == nil {
			t.Error("accepted unrelated crash", raw)
		}
	}
}
