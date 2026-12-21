// Package testlog reduces a go test -json stream to package results and
// explicit skips. Keep dependencies optional only when they are absent.
package testlog

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

type requirements struct {
	packageMS      PackageTimes
	required       map[testKey]bool
	references     map[referenceUse]bool
	repeat         int
	noSkips, quiet bool
}

type testKey struct{ Package, Test string }

type testEvent struct {
	Elapsed float64
	testKey
	Action, Output, Key, Value string
}

type checker struct {
	out         io.Writer
	writeErr    error
	getenv      func(string) string
	noFiles     map[string]bool
	missing     map[testKey]string
	live        map[testKey]map[string]bool
	comparisons map[referenceUse]int

	buffered   map[testKey][]string
	running    map[testKey]bool
	seeds      map[string]string
	seen       map[testKey]int
	pairs      map[testKey]engineCounts
	req        requirements
	passed     int
	failed     int
	unexpected int
}

type verifyOptions struct {
	required                           string
	repeat                             int
	noSkips, external, browsers, quiet bool
}

func Run(args []string, in io.Reader, out, diagnostics io.Writer) int {
	return PackageTimes(nil).Run(args, in, out, diagnostics)
}

// PackageTimes records elapsed milliseconds from go test package events.
type PackageTimes map[string]int64

func (times PackageTimes) Run(args []string, in io.Reader, out, diagnostics io.Writer) int {
	flags := flag.NewFlagSet("testlog", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	var opts verifyOptions
	var fuzz, progress, all bool
	flags.BoolVar(&opts.quiet, "quiet", false, "omit passing package output")
	flags.BoolVar(&all, "standalone", false, "require every check in the standalone inventory")
	flags.StringVar(&opts.required, "require", "", "space-separated package.TestName requirements")
	flags.IntVar(&opts.repeat, "repeat", 1, "expected passing runs per required test")
	flags.BoolVar(&opts.noSkips, "no-skips", false, "treat every skipped test as unexpected")
	flags.BoolVar(&fuzz, "list-fuzz", false, "extract targets from go test -json -list '^Fuzz'")
	flags.BoolVar(&progress, "fuzz-count", false, "count Go fuzz executions after corpus replay")
	flags.BoolVar(&opts.external, "external", false, "require live reference comparisons and reject every skip")
	flags.BoolVar(&opts.browsers, "browsers", false, "require the cross-engine inventory and reject every skip")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 || opts.external && opts.browsers || (fuzz || progress) && flags.NFlag() != 1 {
		flags.Usage()
		return 2
	}
	if fuzz || progress {
		command := listFuzz
		if progress {
			command = countFuzz
		}
		if err := command(in, out); err != nil {
			_, _ = fmt.Fprintln(diagnostics, err)
			return 1
		}
		return 0
	}

	if all {
		opts.required += "\n" + standalone()
	}
	return opts.verify(in, diagnostics, times)
}

func (opts verifyOptions) verify(in io.Reader, diagnostics io.Writer, times PackageTimes) int {
	req, err := parseRequirements(opts.required, opts.repeat)
	if err != nil {
		_, _ = fmt.Fprintln(diagnostics, err)
		return 2
	}
	req.packageMS = times
	req.quiet = opts.quiet
	req.noSkips = opts.noSkips || opts.external || opts.browsers
	if opts.browsers || opts.external {
		browser := opts.browsers || os.Getenv("GRAIL_PLAYWRIGHT") != ""
		if err := req.requireReferences(browser, opts.browsers); err != nil {
			_, _ = fmt.Fprintln(diagnostics, err)
			return 2
		}
		if opts.external {
			req.requireCampfire(browser)
		}
	}
	if err := checkWith(in, diagnostics, os.Getenv, req); err != nil {
		_, _ = fmt.Fprintln(diagnostics, err)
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
		pairs:       pairedSuites(req.required),
	}
	if err := c.decode(in); err != nil {
		return err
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
	return c.verifyRequirements()
}

func (c *checker) report(format string, args ...any) {
	if c.writeErr == nil {
		_, c.writeErr = fmt.Fprintf(c.out, format, args...)
	}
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
		c.report("%s", e.Output)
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
	c.observeEngine(e.testKey)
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
	c.report("INCOMPLETE %s\n", name)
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
		if c.req.quiet {
			return
		}
	}
	if seed, ok := strings.CutPrefix(trimmed, "-test.shuffle "); ok {
		c.seeds[pkg] = strings.TrimSpace(seed)
		return
	}
	if c.req.quiet && (strings.HasPrefix(trimmed, "ok ") || strings.HasPrefix(trimmed, "ok\t")) {
		return
	}
	if trimmed == "PASS" || trimmed == "FAIL" || strings.HasPrefix(trimmed, "coverage:") {
		return
	}
	if seed := c.seeds[pkg]; seed != "" && (strings.HasPrefix(output, "ok ") || strings.HasPrefix(output, "FAIL\t")) {
		c.report("%s\tshuffle=%s\n", strings.TrimRight(output, "\r\n"), seed)
		return
	}
	c.report("%s", output)
}

func (c *checker) handleSkip(e testEvent) {
	if e.Test == "" {
		if !c.noFiles[e.Package] {
			c.report("SKIP %s (package)\n", e.Package)
			c.unexpected++
		}
		return
	}
	lines := c.buffered[e.testKey]
	delete(c.buffered, e.testKey)
	name := c.missing[e.testKey]
	if !c.req.noSkips && !c.req.required[e.root()] && referenceMinimum[name] > 0 && c.getenv(name) == "" {
		c.report("SKIP %s.%s missing %s\n", e.Package, e.Test, name)
		return
	}
	c.unexpected++
	c.report("UNEXPECTED SKIP %s.%s\n", e.Package, e.Test)
	for _, line := range lines {
		c.report("%s", line)
	}
}

func (c *checker) handleFail(e testEvent) {
	c.failed++
	if e.Test == "" {
		return
	}
	if seed := c.seeds[e.Package]; seed != "" {
		c.report("FAIL %s.%s (shuffle=%s)\n", e.Package, e.Test, seed)
	}
	for _, line := range c.buffered[e.testKey] {
		c.report("%s", line)
	}
	delete(c.buffered, e.testKey)
}

func (k testKey) root() testKey {
	k.Test, _, _ = strings.Cut(k.Test, "/")
	return k
}

func (c *checker) verifyRequirements() error {
	req, seen := c.req, c.seen
	if len(req.required) == 0 {
		return c.writeErr
	}
	failed := false
	for key := range req.required {
		if seen[key] != req.repeat {
			c.report("%s.%s passed %d times, expected %d\n", key.Package, key.Test, seen[key], req.repeat)
			failed = true
		}
	}
	if failed {
		return fmt.Errorf("testlog: required verification checks failed")
	}
	if len(c.pairs) > 0 && !req.quiet {
		c.report("%d paired suites passed on PostgreSQL and SQLite per run\n", len(c.pairs))
	}
	c.report("%d required tests passed per run, %d run(s)\n", len(req.required), req.repeat)
	return c.writeErr
}

func (c *checker) decode(in io.Reader) error {
	dec := jsontext.NewDecoder(in)
	for {
		var e testEvent
		err := json.UnmarshalDecode(dec, &e)
		if err == io.EOF {
			break
		}
		if err != nil {
			for key := range c.running {
				c.incomplete(key)
			}
			// The decoder can read ahead past a partial event. Preserve both that
			// buffer and bytes still in the pipe, including non-JSON panic output.
			c.report("%s", dec.UnreadBuffer())
			_, copyErr := io.Copy(c.out, in)
			return errors.Join(err, copyErr)
		}
		if c.req.packageMS != nil && e.Test == "" && (e.Action == "pass" || e.Action == "fail") {
			c.req.packageMS[e.Package] = int64(e.Elapsed*1000 + 0.5)
		}
		c.handle(e)
	}
	return nil
}
