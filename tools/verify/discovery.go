package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/tools/testlog"
)

func testTimeout(budget string) (string, error) {
	d, err := time.ParseDuration(budget)
	if err != nil || d <= 0 || d+15*time.Minute < d {
		return "", fmt.Errorf("invalid verification duration %q (expected a positive duration)", budget)
	}
	return "-timeout=" + (d + 15*time.Minute).String(), nil
}

func discovery(r runner) error {
	duration := setting("GRAIL_SOAK", "6h")
	if _, err := testTimeout(duration); err != nil {
		return err
	}
	if _, err := testTimeout(setting("GRAIL_FUZZTIME", "30m")); err != nil {
		return err
	}
	plan, err := schedulePlan()
	if err != nil {
		return err
	}
	if err = buildLinux(r); err != nil {
		return err
	}
	history, err := historyPath()
	if err != nil {
		return err
	}
	parent := filepath.Dir(history)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	r.metrics, err = os.MkdirTemp(parent, "discovery-"+time.Now().UTC().Format("20060102T150405Z")+"-")
	if err != nil {
		return err
	}
	r.progress.metrics = r.metrics
	_, _ = fmt.Fprintln(r.progress.out, "metrics:", r.metrics)
	tasks := append(linuxSoaks(duration), task{"fuzz", discoveryFuzz}, task{"schedules", func(child runner) error { return runSchedules(child, plan) }})
	return r.parallel(4, tasks)
}

func discoveryFuzz(r runner) error {
	r.longFuzz = true
	return replayAndFuzz(r, setting("GRAIL_FUZZTIME", "30m"))
}

// Assign disjoint ranges across the model suites. A single-seed replay
// exercises every suite so it survives additions to the manifest.
func schedulePlan() ([]task, error) {
	runs, err := strconv.Atoi(setting("GRAIL_SIM_RUNS", "100000"))
	if err != nil || runs < 1 || runs > 10000000 {
		return nil, errors.New("expected GRAIL_SIM_RUNS between 1 and 10000000")
	}
	seed, err := strconv.ParseUint(setting("GRAIL_SIM_SEED", strconv.FormatInt(time.Now().UnixNano(), 10)), 10, 64)
	if err != nil || seed > ^uint64(0)-uint64(runs-1) {
		return nil, errors.New("invalid GRAIL_SIM_SEED range")
	}
	return modelTasks(seed, runs), nil
}

func modelTasks(seed uint64, runs int) []task {
	var names []string
	for pkg, tests := range testlog.Suites() {
		for _, test := range tests {
			if strings.HasSuffix(test, "Schedule") {
				names = append(names, pkg+"."+test)
			}
		}
	}
	slices.Sort(names)
	var plan []task
	for i, label := range names {
		count := runs / len(names)
		if i < runs%len(names) {
			count++
		}
		if runs == 1 {
			count = 1
		}
		if count <= 0 {
			break
		}
		first := seed
		plan = append(plan, task{label, func(child runner) error { return scheduleBatches(child, label, first, count) }})
		if runs != 1 {
			seed += uint64(count)
		}
	}
	return plan
}

func schedules(r runner) error {
	plan, err := schedulePlan()
	if err != nil {
		return err
	}
	return runSchedules(r, plan)
}

func runSchedules(r runner, plan []task) error {
	return r.database(func(db runner) error { return db.with("GRAIL_SIM_LONG=1").parallel(2, plan) })
}

func scheduleBatches(r runner, label string, seed uint64, count int) error {
	i := strings.LastIndexByte(label, '.')
	pkg, name := label[:i], label[i+1:]
	for count > 0 {
		n := min(count, 250)
		start := time.Now()
		batch := r.with(fmt.Sprintf("GRAIL_SIM_SEED=%d", seed), fmt.Sprintf("GRAIL_SIM_RUNS=%d", n))
		_, _ = fmt.Fprintf(r.out, "GRAIL_SIM_SEED=%d GRAIL_SIM_RUNS=%d\n", seed, n)
		err := batch.events([]string{"-no-skips", "-require", label}, "-race", "-count=1", "-timeout=45m", "-run=^"+name+"$", pkg)
		if r.metrics != "" {
			line := fmt.Sprintf(`{"suite":%q,"seed":"%d","runs":%d,"elapsed_ms":%d,"passed":%t}`+"\n", label, seed, n, time.Since(start).Milliseconds(), err == nil)
			err = errors.Join(err, appendSample(r.metrics, metricName(pkg, name), line))
		}
		if err != nil {
			return err
		}
		count -= n
		seed += uint64(n)
	}
	return nil
}

func appendSample(dir, name, line string) error {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600) //nolint:gosec // Private per-run metrics directory.
	if err != nil {
		return err
	}
	_, err = f.WriteString(line)
	return errors.Join(err, f.Close())
}

var fuzzSample = regexp.MustCompile(`(?m)^fuzz: elapsed: ([0-9hms.]+), execs: ([0-9]+) .*new interesting: ([0-9]+) \(total: ([0-9]+)\)`)

func recordFuzz(dir, pkg, name string, raw []byte) error {
	var lines strings.Builder
	var previous string
	for _, m := range fuzzSample.FindAllSubmatch(raw, -1) {
		if string(m[0]) == previous {
			continue
		}
		previous = string(m[0])
		fmt.Fprintf(&lines, `{"target":%q,"elapsed":%q,"execs":%s,"new_interesting":%s,"corpus":%s}`+"\n", pkg+"."+name, m[1], m[2], m[3], m[4])
	}
	if lines.Len() == 0 {
		return errors.New("no fuzz progress samples")
	}
	return appendSample(dir, metricName(pkg, name), lines.String())
}

func metricName(pkg, name string) string {
	return strings.ReplaceAll(strings.TrimPrefix(pkg, prefix), "/", ".") + "." + name + ".jsonl"
}
