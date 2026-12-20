// Command testlog reduces a go test -json stream to package results and
// explicit skips. Keep dependencies optional only when they are absent.
package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

type requirements struct {
	required   map[testKey]bool
	repeat     int
	noSkips    bool
	references map[string]int
}

type testKey struct{ Package, Test string }

type testEvent struct {
	testKey
	Action, Output, Key, Value string
}

type checker struct {
	out         io.Writer
	getenv      func(string) string
	req         requirements
	noFiles     map[string]bool
	missing     map[testKey]string
	live        map[testKey]map[string]bool
	comparisons map[referenceUse]int

	buffered   map[testKey][]string
	running    map[testKey]bool
	seeds      map[string]string
	seen       map[testKey]int
	passed     int
	failed     int
	unexpected int
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, in io.Reader, out, diagnostics io.Writer) int {
	flags := flag.NewFlagSet("testlog", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	var requireFlag string
	var repeat int
	var noSkips, fuzz, external bool
	flags.StringVar(&requireFlag, "require", "", "space-separated package.TestName requirements")
	flags.IntVar(&repeat, "repeat", 1, "expected passing runs per required test")
	flags.BoolVar(&noSkips, "no-skips", false, "treat every skipped test as unexpected")
	flags.BoolVar(&fuzz, "list-fuzz", false, "extract targets from go test -json -list '^Fuzz'")
	flags.BoolVar(&external, "external", false, "require live reference comparisons and reject every skip")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 || fuzz && flags.NFlag() != 1 {
		flags.Usage()
		return 2
	}
	if fuzz {
		if err := listFuzz(in, out); err != nil {
			fmt.Fprintln(diagnostics, err)
			return 1
		}
		return 0
	}

	req, err := parseRequirements(requireFlag, repeat)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 2
	}
	req.noSkips = noSkips || external
	if external {
		browser := os.Getenv("GRAIL_PLAYWRIGHT") != ""
		req.references = referenceCounts(browser)
		req.requireCampfire(browser)
		if browser {
			req.required[testKey{"github.com/mbriggs/grail/examples/guides/web", "TestBrowserTutorial"}] = true
		}
	}
	if err := checkWith(in, diagnostics, os.Getenv, req); err != nil {
		fmt.Fprintln(diagnostics, err)
		return 1
	}
	return 0
}

func parseRequirements(spec string, repeat int) (requirements, error) {
	req := requirements{repeat: repeat, required: map[testKey]bool{}}
	if repeat <= 0 {
		return req, fmt.Errorf("testlog: repeat must be positive, got %d", repeat)
	}
	for _, name := range strings.Fields(spec) {
		i := strings.LastIndexByte(name, '.')
		if i <= 0 || !strings.HasPrefix(name[i+1:], "Test") || len(name[i+1:]) == 4 || strings.ContainsAny(name[i+1:], "=/") {
			return req, fmt.Errorf("testlog: expected package.TestName, got %q", name)
		}
		key := testKey{name[:i], name[i+1:]}
		if req.required[key] {
			return req, fmt.Errorf("testlog: duplicate requirement %q", name)
		}
		req.required[key] = true
	}
	return req, nil
}

func check(in io.Reader, out io.Writer, getenv func(string) string) error {
	return checkWith(in, out, getenv, requirements{repeat: 1})
}

func checkWith(in io.Reader, out io.Writer, getenv func(string) string, req requirements) error {
	c := &checker{
		out:         out,
		getenv:      getenv,
		req:         req,
		noFiles:     map[string]bool{},
		missing:     map[testKey]string{},
		live:        map[testKey]map[string]bool{},
		comparisons: map[referenceUse]int{},
		buffered:    map[testKey][]string{},
		running:     map[testKey]bool{},
		seeds:       map[string]string{},
		seen:        map[testKey]int{},
	}
	dec := jsontext.NewDecoder(in)
	for {
		var e testEvent
		err := json.UnmarshalDecode(dec, &e)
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
	if err := c.checkReferences(); err != nil {
		return err
	}
	return verifyRequirements(out, req, c.seen)
}

func (c *checker) handle(e testEvent) {
	switch e.Action {
	case "start", "run":
		c.running[e.testKey] = true
	case "pass", "skip", "fail":
		defer delete(c.missing, e.testKey)
		defer delete(c.live, e.testKey)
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
	case "attr":
		c.attribute(e)
	case "build-output":
		fmt.Fprint(c.out, e.Output)
	case "build-fail":
		c.failed++
	case "output":
		c.handleOutput(e)
	case "pass":
		c.handlePass(e)
	case "skip":
		c.handleSkip(e)
	case "fail":
		c.handleFail(e)
	}
}

func (c *checker) handlePass(e testEvent) {
	delete(c.buffered, e.testKey)
	for variable := range c.live[e.testKey] {
		c.comparisons[referenceUse{e.testKey, variable}]++
	}
	if e.Test == "" {
		c.passed++
		return
	}
	if c.req.required[e.testKey] {
		c.seen[e.testKey]++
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
		if !c.noFiles[e.Package] {
			fmt.Fprintf(c.out, "SKIP %s (package)\n", e.Package)
			c.unexpected++
		}
		return
	}
	lines := c.buffered[e.testKey]
	delete(c.buffered, e.testKey)
	name := c.missing[e.testKey]
	if !c.req.noSkips && !c.req.required[e.root()] && referenceMinimum[name] > 0 && c.getenv(name) == "" {
		fmt.Fprintf(c.out, "SKIP %s.%s missing %s\n", e.Package, e.Test, name)
		return
	}
	c.unexpected++
	fmt.Fprintf(c.out, "UNEXPECTED SKIP %s.%s\n", e.Package, e.Test)
	for _, line := range lines {
		fmt.Fprint(c.out, line)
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

func verifyRequirements(out io.Writer, req requirements, seen map[testKey]int) error {
	if len(req.required) == 0 {
		return nil
	}
	failed := false
	for key := range req.required {
		if seen[key] != req.repeat {
			fmt.Fprintf(out, "%s.%s passed %d times, expected %d\n", key.Package, key.Test, seen[key], req.repeat)
			failed = true
		}
	}
	if failed {
		return fmt.Errorf("testlog: required verification checks failed")
	}
	fmt.Fprintf(out, "%d required tests passed per run, %d run(s)\n", len(req.required), req.repeat)
	return nil
}
