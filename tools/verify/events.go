package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// Tests with these names need Rails, a Solid gem or a browser. They may skip before a
// commit if they say which tool is missing. The slow run has them all and allows none to skip.
var live = regexp.MustCompile("^Test(Rails|Solid|Browser)")

func (r runner) goTest(maySkip *regexp.Regexp, args ...string) error {
	return r.test(maySkip, "go", append([]string{"test", "-json"}, args...)...)
}

// test runs a command that prints the events of go test -json.
func (r runner) test(maySkip *regexp.Regexp, name string, args ...string) error {
	cmd := r.command(name, args...)
	cmd.Stdout = nil
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	err = checkEvents(pipe, r.log, maySkip, r.packages)
	_, drained := io.Copy(io.Discard, pipe)
	return errors.Join(err, drained, cmd.Wait())
}

type testID struct{ Package, Test string }

type event struct {
	testID
	Action, Output, Key string
	Elapsed             float64
}

type events struct {
	log     io.Writer
	maySkip *regexp.Regexp
	output  map[testID][]string // of tests and packages that haven't ended
	seeds   map[string]string
	missing map[testID]bool // tests without a tool that they need
	ran     map[string]int  // passing tests by package
	times   map[string]int64
	wrong   int
}

// checkEvents writes what went wrong to log. A test that skips is wrong unless its name
// may, and so are a test that never ends and a run without tests. If none may skip, the run
// names its packages, so each of them needs a test too.
func checkEvents(in io.Reader, log io.Writer, maySkip *regexp.Regexp, times map[string]int64) error {
	c := events{log: log, maySkip: maySkip, output: map[testID][]string{}, seeds: map[string]string{}, missing: map[testID]bool{}, ran: map[string]int{}, times: times}
	decoder := jsontext.NewDecoder(in)
	for {
		var e event
		err := json.UnmarshalDecode(decoder, &e)
		if err == io.EOF {
			break
		}
		if err != nil {
			c.unfinished("")
			_, copyErr := io.Copy(log, io.MultiReader(strings.NewReader(string(decoder.UnreadBuffer())), in))
			return errors.Join(err, copyErr)
		}
		c.handle(e)
	}
	c.unfinished("")
	if c.wrong > 0 {
		return fmt.Errorf("%d tests or packages failed, skipped or never ended", c.wrong)
	}
	if len(c.ran) == 0 {
		return errors.New("no tests ran")
	}
	return nil
}

func (c *events) handle(e event) {
	switch e.Action {
	case "start", "run":
		c.output[e.testID] = nil
	case "attr":
		c.missing[e.testID] = e.Key == "grail.missing"
	case "build-output":
		_, _ = fmt.Fprint(c.log, e.Output)
	case "build-fail":
		c.wrong++
	case "output":
		if seed, ok := strings.CutPrefix(e.Output, "-test.shuffle "); ok && e.Test == "" {
			c.seeds[e.Package] = strings.TrimSpace(seed)
		}
		c.output[e.testID] = append(c.output[e.testID], e.Output)
	case "pass", "fail", "skip":
		c.end(e)
	}
}

func (c *events) end(e event) {
	root, _, sub := strings.Cut(e.Test, "/")
	switch {
	case e.Action == "fail":
		c.report("FAIL", e.testID)
	case e.Action == "skip" && e.Test != "" && !(c.missing[e.testID] && c.maySkip != nil && c.maySkip.MatchString(root)):
		c.report("SKIPPED", e.testID)
	case e.Action == "pass" && e.Test != "" && !sub:
		c.ran[e.Package]++
	case e.Test == "" && c.maySkip == nil && c.ran[e.Package] == 0:
		c.report("NO TESTS IN", e.testID)
	}
	delete(c.output, e.testID)
	if e.Test == "" {
		c.times[e.Package] = int64(e.Elapsed * 1000)
		// A process can die without a word about the tests that were running.
		c.unfinished(e.Package)
	}
}

func (c *events) report(what string, id testID) {
	c.wrong++
	name := id.Package
	if id.Test != "" {
		name += "." + id.Test
	}
	if seed := c.seeds[id.Package]; seed != "" {
		name += " -shuffle=" + seed
	}
	_, _ = fmt.Fprintf(c.log, "%s %s\n%s", what, name, strings.Join(c.output[id], ""))
}

func (c *events) unfinished(pkg string) {
	var ids []testID
	for id := range c.output {
		if pkg == "" || id.Package == pkg {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b testID) int { return strings.Compare(a.Package+a.Test, b.Package+b.Test) })
	for _, id := range ids {
		c.report("NEVER ENDED", id)
		delete(c.output, id)
	}
}
