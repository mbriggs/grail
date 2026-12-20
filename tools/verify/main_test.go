package main

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	for _, name := range strings.Fields("git docker golangci-lint govulncheck initdb pg_ctl pgbouncer psql openssl python3 java") {
		if err := os.Link(bin+"/go", bin+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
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
	for _, label := range strings.Fields("p.TestExample record.TestTransactionPool cmd/grail.TestShopEditLoop internal/testcases.TestSoakRound examples/store/web.TestSoak examples/campfire/web.TestSoak record/sqlite/testdata/drivers.TestDriversModernc record/sqlite/testdata/drivers.TestDriversNcruces upgrade.TestUpgrade upgrade.TestPostgresUpgrade stores.TestPostgresUpgrade stores.TestPooledHistory") {
		pkg, test, _ := strings.Cut(label, ".")
		if pkg != "upgrade" && pkg != "stores" {
			pkg = prefix + pkg
		}
		fmt.Fprintf(&events, "{\"Action\":\"pass\",\"Package\":%q,\"Test\":%q}\n", pkg, test)
	}
	events.WriteString("{\"Action\":\"pass\",\"Package\":\"p\"}\n")
	if err := os.WriteFile(bin+"/events", []byte(events.String()), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	return runner{ctx: t.Context(), tmp: t.TempDir(), out: io.Discard}
}

func TestSliceCommands(t *testing.T) {
	r := fixture(t)
	for _, work := range []task{{"static", static}, {"sqlite", sqlite}, {"cross", cross}, {"fuzz", fuzz}, {"drivers", drivers}, {"soak", soak}, {"upgrade", upgrade}, {"postgres", postgres}, {"cold", cold}, {"bench", bench}, {"pooled", durableTests}} {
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
	if err := r.dispatch("report", nil); err == nil {
		t.Fatal("missing profile")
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
	run("release", true)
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
	for _, label := range []string{"go vet", "grail fmt", "grail lint", "golangci-lint tagged", "govulncheck"} {
		if !strings.Contains(string(data), "--- "+label+" ---") {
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
	if rerun("fuzz", "deep", "") != "GRAIL_FUZZTIME=3m bin/verify fuzz" {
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
