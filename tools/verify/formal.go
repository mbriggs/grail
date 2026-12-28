package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mbriggs/grail/tools/testlog"
)

var counterexamples = map[string]string{
	"Socket":    "EarlyClose:Joined EarlyReturn:Backpressure",
	"Switch":    "noFence:NoStale filterErrors:NoLostEvent dropResult:Authorized",
	"Lease":     "attempt:Owned tokenOnly:Owned deadlineOnly:Owned",
	"Admission": "gap:WithinCapacity unfenced:Fenced recount:BatchBalanced",
	"Replay":    "gap:Matches",
	"Refresh":   "steal:OneLoader unfenced:TokenFence pruneLive:NoLivePrune",
	"Retention": "retireHead:HeadRetained skip:Contiguous reuse:CurrentRegistration",
}

// tlcURL is a release that upstream doesn't rebuild. The jar of v1.8.0 changes under
// the same address, so a digest of it can't be fetched again.
const (
	tlcURL    = "https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar"
	tlcDigest = "936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88"
)

func formal(r runner) error {
	jar, err := filepath.Abs(setting("GRAIL_TLC", "tla2tools.jar"))
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(jar) //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
	if err != nil {
		return fmt.Errorf("%w. Download %s and set GRAIL_TLC to its path", err, tlcURL)
	}
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != tlcDigest {
		return fmt.Errorf("%s isn't the pinned TLC. Download %s", jar, tlcURL)
	}
	return runModels(r, jar)
}

func runModels(r runner, jar string) error {
	data, err := os.ReadFile("tools/testlog/contracts.txt")
	if err != nil {
		return err
	}
	var tasks []task
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		for _, field := range fields[1:] {
			if names, ok := strings.CutPrefix(field, "formal="); ok {
				for name := range strings.SplitSeq(names, ",") {
					tasks = append(tasks, task{name, func(r runner) error { return model(r, jar, fields[0]+"/testdata/formal", name) }})
				}
			}
		}
	}
	if len(tasks) != len(counterexamples) {
		return errors.New("formal model inventory mismatch")
	}
	return r.parallel(2, tasks)
}

func observations(r runner, src, dir string) error {
	raw, err := r.with("GRAIL_SIM_RUNS=1").command("go", "test", "-race", "-json", "-count=1", "-run=^TestCapacitySchedule$", "./job").Output()
	if testlog.Run([]string{"-quiet", "-no-skips", "-require", prefix + "job.TestCapacitySchedule"}, bytes.NewReader(raw), r.out, r.out) != 0 || err != nil {
		return errors.Join(err, errors.New("invalid capacity trace"))
	}
	cmd := r.command("python3", src+"/observations.py")
	cmd.Stdin = bytes.NewReader(raw)
	data, err := cmd.Output()
	if err != nil {
		return err
	}
	return os.WriteFile(dir+"/Observations.tla", data, 0600) //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
}

func model(r runner, jar, src, name string) error {
	dir := r.tmp + "/" + name
	if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
		return err
	}
	if name == "Replay" {
		if err := observations(r, src, dir); err != nil {
			return err
		}
	}
	cfg, err := os.ReadFile(dir + "/" + name + ".cfg") //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
	if err != nil {
		return err
	}
	if counterexamples[name] == "" {
		return fmt.Errorf("missing control for %s", name)
	}
	for _, spec := range strings.Fields(name + " " + counterexamples[name]) {
		variant, invariant, negative := strings.Cut(spec, ":")
		if negative && name != "Socket" {
			pattern := regexp.MustCompile("(?m)^CONSTANT (Fault|Fence) = .*")
			changed := pattern.ReplaceAll(cfg, []byte("CONSTANT $1 = \""+variant+"\""))
			if err := os.WriteFile(dir+"/"+variant+".cfg", changed, 0600); err != nil { //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
				return err
			}
		}
		cmd := r.command("java", "-XX:ActiveProcessorCount=2", "-XX:+UseParallelGC", "-Xmx1g", "-cp", jar, "tlc2.TLC", "-workers", "1", "-seed", "1", "-config", variant+".cfg", name+".tla")
		cmd.Dir = dir
		raw, err := cmd.Output()
		if tlcResult(err, raw, invariant) {
			continue
		}
		return errors.Join(err, fmt.Errorf("TLC %s: %s", spec, raw))
	}
	return nil
}

func tlcResult(err error, raw []byte, invariant string) bool {
	if invariant == "" && err == nil && bytes.Contains(raw, []byte("Model checking completed. No error has been found.")) && bytes.Contains(raw, []byte("distinct states found, 0 states left on queue")) {
		return true
	}
	var exit *exec.ExitError
	return invariant != "" && errors.As(err, &exit) && exit.ExitCode() == 12 && bytes.Contains(raw, []byte("Invariant "+invariant+" is violated."))
}
