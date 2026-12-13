// Command testlog reduces a go test -json stream to package results and
// explicit skips. Keep dependencies optional only when they are absent.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	if err := check(os.Stdin, os.Stderr, os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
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
	type test struct{ Package, Test string }
	type event struct {
		test
		Action, Output string
	}
	dec := json.NewDecoder(in)
	reasons := map[test]string{}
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
			}
		case "skip":
			// Packages without test files also emit a skip.
			if e.Test == "" {
				continue
			}
			reason := reasons[e.test]
			fmt.Fprintf(out, "SKIP %s.%s %s\n", e.Package, e.Test, reason)
			if !optional(reason, getenv) {
				unexpected++
			}
		case "fail":
			return fmt.Errorf("%s %s failed", e.Package, e.Test)
		}
	}
	if passed == 0 || unexpected != 0 {
		return fmt.Errorf("testlog: %d packages passed, %d unexpected skips", passed, unexpected)
	}
	return nil
}
