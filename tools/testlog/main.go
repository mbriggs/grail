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
}

func main() {
	var requireFlag, casesFlag string
	var repeat int
	flag.StringVar(&requireFlag, "require", "", "space- or comma-separated required test names without Test prefix")
	flag.StringVar(&casesFlag, "cases", "", "comma-separated Name=Count required leaf subtest counts")
	flag.IntVar(&repeat, "repeat", 1, "expected passing runs per required test")
	flag.Parse()

	req, err := parseRequirements(requireFlag, casesFlag, repeat)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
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
	return strings.Contains(output, "requires Node with WebSocket")
}

func check(in io.Reader, out io.Writer, getenv func(string) string) error {
	return checkWith(in, out, getenv, requirements{repeat: 1})
}

func checkWith(in io.Reader, out io.Writer, getenv func(string) string, req requirements) error {
	type test struct{ Package, Test string }
	type event struct {
		test
		Action, Output string
	}
	requiredSet := make(map[string]bool, len(req.required))
	for _, name := range req.required {
		requiredSet["Test"+name] = true
	}
	dec := json.NewDecoder(in)
	reasons := map[test]string{}
	seen := map[string]int{}
	nested := map[string]bool{}
	passed, unexpected := 0, 0
	for {
		var e event
		err := dec.Decode(&e)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		switch e.Action {
		case "output":
			if e.Test == "" {
				fmt.Fprint(out, e.Output)
			} else if !strings.HasPrefix(strings.TrimSpace(e.Output), "--- SKIP:") {
				reasons[e.test] = strings.TrimSpace(e.Output)
			}
		case "pass":
			delete(reasons, e.test)
			if e.Test == "" {
				passed++
				continue
			}
			recordPass(e.Test, seen, nested)
		case "skip":
			if e.Test == "" {
				continue
			}
			reason := reasons[e.test]
			fmt.Fprintf(out, "SKIP %s.%s %s\n", e.Package, e.Test, reason)
			root := rootTestName(e.Test)
			if requiredSet[root] || !optional(reason, getenv) {
				unexpected++
			}
		case "fail":
			return fmt.Errorf("%s %s failed", e.Package, e.Test)
		}
	}
	if passed == 0 || unexpected != 0 {
		return fmt.Errorf("testlog: %d packages passed, %d unexpected skips", passed, unexpected)
	}
	return verifyRequirements(out, req, seen, nested)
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
