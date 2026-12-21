package main

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func controls(r runner) error {
	raw, err := os.ReadFile("tools/mutations/cases.json")
	if err != nil {
		return err
	}
	var cases [][5]string
	if err = json.Unmarshal(raw, &cases); err != nil {
		return err
	}
	var tasks []task
	for i, c := range cases {
		tasks = append(tasks, task{c[1], func(r runner) error {
			dir := filepath.Join(r.tmp, fmt.Sprintf("control-%d", i))
			if err := os.Mkdir(dir, 0700); err != nil {
				return err
			}
			return mutation(r, c, dir)
		}})
	}
	return r.parallel(6, tasks)
}

func writeOverlay(c [5]string, dir string) error {
	if !filepath.IsLocal(c[0]) || c[4] == "" || c[2] == c[3] {
		return errors.New("invalid control")
	}
	path, err := filepath.Abs(c[0])
	if err != nil {
		return err
	}
	source, err := os.ReadFile(path) //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
	if err != nil {
		return err
	}
	if bytes.Count(source, []byte(c[2])) != 1 {
		return fmt.Errorf("stale replacement in %s", path)
	}
	mutant := dir + "/replacement.go"
	if err = os.WriteFile(mutant, bytes.Replace(source, []byte(c[2]), []byte(c[3]), 1), 0600); err != nil { //nolint:gosec // Local verification uses checked-in commands, configured tool paths and private scratch files.
		return err
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {path: mutant}})
	if err != nil {
		return err
	}
	if err = os.WriteFile(dir+"/overlay.json", overlay, 0600); err != nil {
		return err
	}
	return nil
}

func mutation(r runner, c [5]string, dir string) error {
	if err := writeOverlay(c, dir); err != nil {
		return err
	}
	pkg, test, _ := strings.Cut(c[1], ".")
	if err := r.events([]string{"-no-skips", "-require", prefix + c[1]}, "-count=1", "-run=^"+test+"$", "./"+pkg); err != nil {
		return err
	}
	raw, err := r.command("go", "test", "-count=1", "-timeout=3m", "-json", "-overlay="+dir+"/overlay.json", "-run=^"+test+"$", "./"+pkg).Output()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return errors.Join(err, errors.New("expected assertion failure"))
	}
	return assertion(raw, test, c[4])
}

func assertion(raw []byte, test, want string) error {
	var out strings.Builder
	var failed, packageFailed bool
	for line := range bytes.Lines(raw) {
		var event struct{ Test, Action, Output string }
		if err := json.Unmarshal(line, &event); err != nil {
			return err
		}
		if event.Test == "" && event.Action == "fail" {
			packageFailed = true
		}
		if event.Test == test && event.Action == "fail" {
			failed = true
		}
		if event.Test == test || strings.HasPrefix(event.Test, test+"/") {
			out.WriteString(event.Output)
		}
	}
	// A panic in a worker goroutine terminates the package before testing
	// can emit a test-level failure. Require the named test's own stack.
	if !failed && packageFailed && strings.HasPrefix(want, "panic: ") {
		failed = strings.Contains(out.String(), prefix+"internal/assert.That(")
	}
	if !failed || !strings.Contains(out.String(), want) {
		return fmt.Errorf("missing failure %q: %s", want, out.String())
	}
	return nil
}
