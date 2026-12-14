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
	required []string
	cases    map[string]int
	repeat   int
	noSkips  bool
}

type testKey struct{ Package, Test string }

type testEvent struct {
	testKey
	Action, Output string
}

type checker struct {
	out         io.Writer
	getenv      func(string) string
	req         requirements
	requiredSet map[string]bool
	reasons     map[testKey]string
	buffered    map[testKey][]string
	running     map[testKey]bool
	seeds       map[string]string
	seen        map[string]int
	nested      map[string]bool
	passed      int
	failed      int
	unexpected  int
}

func main() {
	var requireFlag, casesFlag string
	var repeat int
	var noSkips bool
	flag.StringVar(&requireFlag, "require", "", "space- or comma-separated required test names without Test prefix")
	flag.StringVar(&casesFlag, "cases", "", "comma-separated Name=Count required leaf subtest counts")
	flag.IntVar(&repeat, "repeat", 1, "expected passing runs per required test")
	flag.BoolVar(&noSkips, "no-skips", false, "treat every skipped test as unexpected")
	flag.Parse()

	req, err := parseRequirements(requireFlag, casesFlag, repeat)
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

func parseRequirements(requireFlag, casesFlag string, repeat int) (requirements, error) {
	req := requirements{repeat: repeat, cases: map[string]int{}}
	if repeat <= 0 {
		return req, fmt.Errorf("testlog: repeat must be positive, got %d", repeat)
	}
	for _, name := range strings.Fields(strings.ReplaceAll(requireFlag, ",", " ")) {
		req.required = append(req.required, name)
	}
	for _, entry := range strings.Fields(strings.ReplaceAll(casesFlag, ",", " ")) {
		name, raw, ok := strings.Cut(entry, "=")
		n, err := strconv.Atoi(raw)
		if !ok || name == "" || err != nil || n <= 0 {
			return req, fmt.Errorf("testlog: invalid case count %q", entry)
		}
		req.cases[name] = n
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
		out:         out,
		getenv:      getenv,
		req:         req,
		requiredSet: make(map[string]bool, len(req.required)),
		reasons:     map[testKey]string{},
		buffered:    map[testKey][]string{},
		running:     map[testKey]bool{},
		seeds:       map[string]string{},
		seen:        map[string]int{},
		nested:      map[string]bool{},
	}
	for _, name := range req.required {
		c.requiredSet["Test"+name] = true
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
		delete(c.reasons, e.testKey)
		delete(c.buffered, e.testKey)
		if e.Test == "" {
			c.passed++
			return
		}
		recordPass(e.Test, c.seen, c.nested)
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
	trimmed := strings.TrimSpace(e.Output)
	if !strings.HasPrefix(trimmed, "--- SKIP:") {
		c.reasons[e.testKey] = trimmed
	}
}

func (c *checker) handlePackageOutput(pkg, output string) {
	trimmed := strings.TrimSpace(output)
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
	delete(c.buffered, e.testKey)
	if e.Test == "" {
		return
	}
	reason := c.reasons[e.testKey]
	delete(c.reasons, e.testKey)
	fmt.Fprintf(c.out, "SKIP %s.%s %s\n", e.Package, e.Test, reason)
	root := rootTestName(e.Test)
	if c.req.noSkips || c.requiredSet[root] || !optional(reason, c.getenv) {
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
	delete(c.reasons, e.testKey)
}

func rootTestName(name string) string {
	root, _, _ := strings.Cut(name, "/")
	return root
}

func recordPass(name string, seen map[string]int, nested map[string]bool) {
	seen[name]++
	parts := strings.Split(name, "/")
	parent := parts[0]
	for _, part := range parts[1:] {
		nested[parent] = true
		parent += "/" + part
	}
}

func verifyRequirements(out io.Writer, req requirements, seen map[string]int, nested map[string]bool) error {
	if len(req.required) == 0 && len(req.cases) == 0 {
		return nil
	}
	failed := false
	for _, name := range req.required {
		test := "Test" + name
		if seen[test] != req.repeat {
			fmt.Fprintf(out, "%s passed %d times, expected %d\n", test, seen[test], req.repeat)
			failed = true
		}
	}
	leaves := map[string]int{}
	for name, count := range seen {
		if nested[name] {
			continue
		}
		leaves[rootTestName(name)] += count
	}
	for name, want := range req.cases {
		test := "Test" + name
		if leaves[test] != want*req.repeat {
			fmt.Fprintf(out, "%s ran %d cases, expected %d\n", test, leaves[test], want*req.repeat)
			failed = true
		}
	}
	if failed {
		return fmt.Errorf("testlog: required verification checks failed")
	}
	fmt.Fprintf(out, "%d required tests passed per run, %d run(s)\n", len(req.required), req.repeat)
	return nil
}
