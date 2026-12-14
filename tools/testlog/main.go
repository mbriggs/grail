// Command testlog reduces a go test -json stream to package results and
// explicit skips. Keep dependencies optional only when they are absent.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

type requirements struct {
	required map[testKey]int
	repeat   int
	noSkips  bool
}

type testKey struct{ Package, Test string }

type testEvent struct {
	testKey
	Action, Output string
}

type checker struct {
	out     io.Writer
	getenv  func(string) string
	req     requirements
	noFiles map[string]bool

	buffered   map[testKey][]string
	running    map[testKey]bool
	seeds      map[string]string
	seen       map[testKey]int
	nested     map[testKey]bool
	passed     int
	failed     int
	unexpected int
}

func main() {
	var requireFlag string
	var repeat int
	var noSkips bool
	flag.StringVar(&requireFlag, "require", "", "space-separated package.TestName[=leafCount] requirements")
	flag.IntVar(&repeat, "repeat", 1, "expected passing runs per required test")
	flag.BoolVar(&noSkips, "no-skips", false, "treat every skipped test as unexpected")
	flag.Parse()

	req, err := parseRequirements(requireFlag, repeat)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	req.noSkips = noSkips
	if err := checkWith(os.Stdin, os.Stderr, os.Getenv, req); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func parseRequirements(spec string, repeat int) (requirements, error) {
	req := requirements{repeat: repeat, required: map[testKey]int{}}
	if repeat <= 0 {
		return req, fmt.Errorf("testlog: repeat must be positive, got %d", repeat)
	}
	for _, entry := range strings.Fields(spec) {
		name, raw, counted := strings.Cut(entry, "=")
		i := strings.LastIndexByte(name, '.')
		if i <= 0 || !strings.HasPrefix(name[i+1:], "Test") || len(name[i+1:]) == 4 {
			return req, fmt.Errorf("testlog: expected package.TestName, got %q", entry)
		}
		key := testKey{name[:i], name[i+1:]}
		if _, ok := req.required[key]; ok {
			return req, fmt.Errorf("testlog: duplicate requirement %q", name)
		}
		count := 0
		if counted {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				return req, fmt.Errorf("testlog: invalid case count %q", entry)
			}
			count = n
		}
		req.required[key] = count
	}
	return req, nil
}

func optional(output string, getenv func(string) string) bool {
	for _, key := range []string{"GRAIL_ACTIVE_SUPPORT_LIB", "GRAIL_RAILS_ROOT", "GRAIL_SOLID_QUEUE_ROOT", "GRAIL_SOLID_CACHE_ROOT", "GRAIL_PLAYWRIGHT"} {
		if strings.Contains(output, key+" ") && getenv(key) == "" {
			return true
		}
	}
	return strings.Contains(output, "requires Node with WebSocket") && getenv("GRAIL_RAILS_ROOT") == ""
}

func check(in io.Reader, out io.Writer, getenv func(string) string) error {
	return checkWith(in, out, getenv, requirements{repeat: 1})
}

func checkWith(in io.Reader, out io.Writer, getenv func(string) string, req requirements) error {
	c := &checker{
		out:      out,
		getenv:   getenv,
		req:      req,
		noFiles:  map[string]bool{},
		buffered: map[testKey][]string{},
		running:  map[testKey]bool{},
		seeds:    map[string]string{},
		seen:     map[testKey]int{},
		nested:   map[testKey]bool{},
	}
	dec := json.NewDecoder(in)
	for {
		var e testEvent
		err := dec.Decode(&e)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		c.handle(e)
	}
	for key := range c.running {
		c.incomplete(key)
	}
	if c.failed > 0 {
		return fmt.Errorf("testlog: %d failure(s)", c.failed)
	}
	if c.passed == 0 || c.unexpected != 0 {
		return fmt.Errorf("testlog: %d packages passed, %d unexpected skips", c.passed, c.unexpected)
	}
	return verifyRequirements(out, req, c.seen, c.nested)
}

func (c *checker) handle(e testEvent) {
	switch e.Action {
	case "start", "run":
		c.running[e.testKey] = true
	case "pass", "skip", "fail":
		delete(c.running, e.testKey)
		// A process can die without reporting individual test failures.
		if e.Test == "" {
			for key := range c.running {
				if key.Package == e.Package {
					c.incomplete(key)
				}
			}
		}
	}
	switch e.Action {
	case "build-output":
		fmt.Fprint(c.out, e.Output)
	case "build-fail":
		c.failed++
	case "output":
		c.handleOutput(e)
	case "pass":
		delete(c.buffered, e.testKey)
		if e.Test == "" {
			c.passed++
			return
		}
		c.recordPass(e.testKey)
	case "skip":
		c.handleSkip(e)
	case "fail":
		c.handleFail(e)
	}
}

func (c *checker) incomplete(key testKey) {
	delete(c.running, key)
	name := key.Package
	if key.Test != "" {
		name += "." + key.Test
	}
	fmt.Fprintf(c.out, "INCOMPLETE %s\n", name)
	c.handleFail(testEvent{testKey: key})
}

func (c *checker) handleOutput(e testEvent) {
	if e.Test == "" {
		c.handlePackageOutput(e.Package, e.Output)
		return
	}
	c.buffered[e.testKey] = append(c.buffered[e.testKey], e.Output)
}

func (c *checker) handlePackageOutput(pkg, output string) {
	trimmed := strings.TrimSpace(output)
	if strings.HasPrefix(trimmed, "?") && strings.HasSuffix(trimmed, "[no test files]") {
		c.noFiles[pkg] = true
	}
	if seed, ok := strings.CutPrefix(trimmed, "-test.shuffle "); ok {
		c.seeds[pkg] = strings.TrimSpace(seed)
		return
	}
	if trimmed == "PASS" || trimmed == "FAIL" || strings.HasPrefix(trimmed, "coverage:") {
		return
	}
	if seed := c.seeds[pkg]; seed != "" && (strings.HasPrefix(output, "ok ") || strings.HasPrefix(output, "FAIL\t")) {
		fmt.Fprintf(c.out, "%s\tshuffle=%s\n", strings.TrimRight(output, "\r\n"), seed)
		return
	}
	fmt.Fprint(c.out, output)
}

func (c *checker) handleSkip(e testEvent) {
	if e.Test == "" {
		if c.req.noSkips && !c.noFiles[e.Package] {
			fmt.Fprintf(c.out, "SKIP %s (package)\n", e.Package)
			c.unexpected++
		}
		return
	}
	lines := c.buffered[e.testKey]
	delete(c.buffered, e.testKey)
	// Keep the first diagnostic. Cleanup logging can follow t.Skip.
	reason := ""
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "===") && !strings.HasPrefix(line, "---") {
			reason = line
			break
		}
	}
	fmt.Fprintf(c.out, "SKIP %s.%s %s\n", e.Package, e.Test, reason)
	_, required := c.req.required[e.root()]
	if c.req.noSkips || required || !optional(reason, c.getenv) {
		c.unexpected++
	}
}

func (c *checker) handleFail(e testEvent) {
	c.failed++
	if e.Test == "" {
		return
	}
	if seed := c.seeds[e.Package]; seed != "" {
		fmt.Fprintf(c.out, "FAIL %s.%s (shuffle=%s)\n", e.Package, e.Test, seed)
	}
	for _, line := range c.buffered[e.testKey] {
		fmt.Fprint(c.out, line)
	}
	delete(c.buffered, e.testKey)
}

func (k testKey) root() testKey {
	k.Test, _, _ = strings.Cut(k.Test, "/")
	return k
}

func (c *checker) recordPass(key testKey) {
	if _, required := c.req.required[key.root()]; !required {
		return
	}
	c.seen[key]++
	for {
		i := strings.LastIndexByte(key.Test, '/')
		if i < 0 {
			return
		}
		key.Test = key.Test[:i]
		c.nested[key] = true
	}
}

func verifyRequirements(out io.Writer, req requirements, seen map[testKey]int, nested map[testKey]bool) error {
	if len(req.required) == 0 {
		return nil
	}
	leaves := map[testKey]int{}
	for key, count := range seen {
		if !nested[key] && key != key.root() {
			leaves[key.root()] += count
		}
	}
	failed := false
	for key, want := range req.required {
		if seen[key] != req.repeat {
			fmt.Fprintf(out, "%s.%s passed %d times, expected %d\n", key.Package, key.Test, seen[key], req.repeat)
			failed = true
		}
		if want > 0 && leaves[key] != want*req.repeat {
			fmt.Fprintf(out, "%s.%s ran %d cases, expected %d\n", key.Package, key.Test, leaves[key], want*req.repeat)
			failed = true
		}
	}
	if failed {
		return fmt.Errorf("testlog: required verification checks failed")
	}
	fmt.Fprintf(out, "%d required tests passed per run, %d run(s)\n", len(req.required), req.repeat)
	return nil
}
