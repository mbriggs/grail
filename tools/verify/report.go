package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type sliceResult struct {
	PackageMS map[string]int64 `json:"package_ms,omitempty"`
	CheckMS   map[string]int64 `json:"check_ms,omitempty"`
	Name      string           `json:"name"`
	Elapsed   string           `json:"elapsed"`
	Log       string           `json:"log,omitempty"`
	Rerun     string           `json:"rerun"`
	Passed    bool             `json:"passed"`
}

type summary struct {
	Tier    string        `json:"tier"`
	Elapsed string        `json:"elapsed"`
	Metrics string        `json:"metrics_dir,omitempty"`
	LogDir  string        `json:"log_dir,omitempty"`
	Slices  []sliceResult `json:"slices"`
	Passed  bool          `json:"passed"`
}

type progress struct {
	out     io.Writer
	active  map[string]time.Time
	dir     string
	metrics string
	tier    string
	results []sliceResult
	mu      sync.Mutex
}

func (p *progress) start(name string, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active != nil {
		p.active[name] = at
		_, _ = fmt.Fprintln(p.out, "START", name)
	}
}

func (p *progress) heartbeat(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var names []string
	for name, start := range p.active {
		names = append(names, fmt.Sprintf("%s (%s)", name, now.Sub(start).Round(time.Second)))
	}
	if len(names) > 0 {
		slices.Sort(names)
		_, _ = fmt.Fprintln(p.out, "... running:", strings.Join(names, ", "))
	}
}

func (p *progress) watch(ctx context.Context) func() {
	if !commands[p.tier].heartbeat {
		return func() {}
	}
	p.active = make(map[string]time.Time)
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				p.heartbeat(now)
			}
		}
	}()
	return func() { stop(); <-done }
}

var failedSeed = regexp.MustCompile(`GRAIL_SIM_SEED=([0-9]+)`)

func rerun(name, tier, output string) string {
	if major, ok := strings.CutPrefix(name, "postgres-"); ok && supportedMajor(major) {
		matches := failedSeed.FindAllStringSubmatch(output, -1)
		seed := setting("GRAIL_SIM_SEED", "1")
		if len(matches) > 0 {
			seed = matches[len(matches)-1][1]
		}
		return "GRAIL_PG_MAJOR=" + major + " GRAIL_SIM_SEED=" + seed + " GRAIL_SIM_RUNS=1 bin/verify postgres"
	}
	switch name {
	case "setup", "summary":
		name = tier
	case "soak-race", "soak-norace":
		return soakReplay(name, tier)
	case "schedules":
		if matches := failedSeed.FindAllStringSubmatch(output, -1); len(matches) > 0 {
			return "GRAIL_SIM_SEED=" + matches[len(matches)-1][1] + " GRAIL_SIM_RUNS=1 bin/verify schedules"
		}
	case "fuzz", "discovery-fuzz", "deep-fuzz":
		return fuzzReplay(name, tier)
	}
	return "bin/verify " + name
}

func soakReplay(name, tier string) string {
	duration := "15m"
	if tier == "discovery" {
		duration = "6h"
	}
	if tier == "release" {
		duration = "2h"
	}
	command := "GRAIL_SOAK=" + setting("GRAIL_SOAK", duration) + " bin/verify " + name
	if tier == "discovery" || tier == "deep" || tier == "release" || os.Getenv("GRAIL_VERIFY_LINUX") == "1" {
		return "GRAIL_VERIFY_LINUX=1 " + command
	}
	return command
}

func fuzzReplay(name, tier string) string {
	if tier == "discovery" || tier == "discovery-fuzz" {
		return "GRAIL_FUZZTIME=" + setting("GRAIL_FUZZTIME", "30m") + " bin/verify discovery-fuzz"
	}
	if tier == "deep" || tier == "deep-fuzz" {
		if budget := os.Getenv("GRAIL_FUZZTIME"); budget != "" {
			return "GRAIL_FUZZTIME=" + budget + " bin/verify deep-fuzz"
		}
		return "bin/verify deep-fuzz"
	}
	return "bin/verify " + name
}

func tail(output string) string {
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	lines = slices.DeleteFunc(lines, func(line string) bool {
		return strings.HasPrefix(line, "ok ") || strings.HasPrefix(line, "ok\t") || strings.HasPrefix(line, "Benchmark")
	})
	return strings.Join(lines[max(0, len(lines)-60):], "\n")
}

func (p *progress) finish(name string, start time.Time, output string, err error) error {
	return p.complete(sliceResult{Name: name}, start, output, err)
}

func (p *progress) complete(result sliceResult, start time.Time, output string, err error) error {
	name := result.Name
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, name)
	result.Elapsed = time.Since(start).Round(time.Millisecond).String()
	result.Passed = err == nil
	result.Rerun = rerun(name, p.tier, output)
	if err != nil {
		result.Log = filepath.Join(p.dir, name+".log")
		text := output
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += err.Error() + "\n"
		if writeErr := p.save(name+".log", []byte(text)); writeErr != nil {
			err = errors.Join(err, writeErr)
			_, _ = fmt.Fprintln(p.out, writeErr)
		}
		p.showFailure(result, text)
	} else {
		if name == "report" {
			_, _ = fmt.Fprint(p.out, output)
		}
		for line := range strings.Lines(output) {
			if strings.Contains(line, " required tests passed per run,") {
				_, _ = fmt.Fprint(p.out, line)
			}
		}
		_, _ = fmt.Fprintf(p.out, "ok %s (%s)\n", name, result.Elapsed)
	}
	p.results = append(p.results, result)
	return err
}

func (p *progress) publish(start time.Time, stdout io.Writer, err error) error {
	result := summary{Tier: p.tier, Metrics: p.metrics, Passed: err == nil, Elapsed: time.Since(start).Round(time.Millisecond).String(), Slices: p.results}
	if err != nil {
		result.LogDir = p.dir
	}
	data, encodeErr := json.Marshal(result)
	if encodeErr != nil {
		return errors.Join(err, encodeErr)
	}
	if p.tier == "release" {
		path := "verification-" + start.UTC().Format("2006-01-02") + ".json"
		if writeErr := os.WriteFile(path, append(data, '\n'), 0600); writeErr != nil {
			err = p.finish("summary", start, "", writeErr)
			result.Passed = false
			result.LogDir = p.dir
			result.Slices = p.results
			data, _ = json.Marshal(result)
		}
	}
	if result.Passed {
		defer func() { _ = os.RemoveAll(p.dir) }()
	}
	if historyErr := recordTiming(start, result); historyErr != nil {
		_, _ = fmt.Fprintln(p.out, "timing history:", historyErr)
	}
	_, writeErr := fmt.Fprintln(stdout, string(data))
	return errors.Join(err, writeErr)
}

func (p *progress) save(name string, data []byte) error {
	dir, err := os.OpenRoot(p.dir)
	if err != nil {
		return err
	}
	return errors.Join(dir.WriteFile(name, data, 0600), dir.Close())
}

// The host owns the durable failure log for a disposable container.
func (p *progress) showFailure(result sliceResult, text string) {
	if os.Getenv("GRAIL_VERIFY_INNER") == "1" {
		_, _ = fmt.Fprint(p.out, text)
		return
	}
	_, _ = fmt.Fprintf(p.out, "FAIL %s (%s) log=%s rerun=%q\n%s\n", result.Name, result.Elapsed, result.Log, result.Rerun, tail(text))
}
