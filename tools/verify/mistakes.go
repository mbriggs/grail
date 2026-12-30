package main

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// A mistake is planted in a file to see whether a test catches it.
type mistake struct{ file, test, before, after, message string }

func mistakes(r runner) error {
	raw, err := os.ReadFile("tools/mutations/cases.json")
	if err != nil {
		return err
	}
	var rows [][5]string
	if err = json.Unmarshal(raw, &rows); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(r.tmp, "mistakes-")
	if err != nil {
		return err
	}
	r = r.withoutReferences()
	return atOnce(6, rows, func(row [5]string) error {
		m := mistake{row[0], row[1], row[2], row[3], row[4]}
		if err := r.plant(m, dir); err != nil {
			return fmt.Errorf("%s in %s: %w", m.test, m.file, err)
		}
		return nil
	})
}

func (r runner) plant(m mistake, dir string) error {
	overlay, err := m.overlay(dir)
	if err != nil {
		return err
	}
	pkg, test, _ := strings.Cut(m.test, ".")
	command := func(args ...string) *exec.Cmd {
		cmd := r.command("go", append([]string{"test", "-json", "-count=1", "-timeout=3m", "-run=^" + test + "$"}, append(args, "./"+pkg)...)...)
		cmd.Stdout, cmd.Stderr = nil, nil
		return cmd
	}
	out, err := command().Output()
	if err != nil {
		return fmt.Errorf("fails without the mistake: %w\n%s", err, out)
	}
	if err = checkEvents(bytes.NewReader(out), io.Discard, nil, map[string]int64{}); err != nil {
		return err
	}
	out, err = command("-overlay=" + overlay).Output()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return errors.Join(err, errors.New("no test failed"))
	}
	if text, failed := outputOf(out, test); !failed || !strings.Contains(text, m.message) {
		return fmt.Errorf("failed without saying %q:\n%s", m.message, text)
	}
	return nil
}

// outputOf returns what one test printed and whether it failed. A mistake can also break the
// build or another test. A panic outside the test's goroutine only fails the package.
func outputOf(events []byte, test string) (string, bool) {
	var out strings.Builder
	var failed, packageFailed bool
	for line := range bytes.Lines(events) {
		var e event
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		if e.Test == test || strings.HasPrefix(e.Test, test+"/") {
			out.WriteString(e.Output)
		}
		failed = failed || e.Action == "fail" && e.Test == test
		packageFailed = packageFailed || e.Action == "fail" && e.Test == "" && e.Package != ""
	}
	return out.String(), failed || packageFailed && strings.Contains(out.String(), "panic: ")
}

func (m mistake) overlay(dir string) (string, error) {
	path, err := filepath.Abs(m.file)
	if err != nil {
		return "", err
	}
	source, err := os.ReadFile(path) //nolint:gosec // The checked-in list names it.
	if err != nil {
		return "", err
	}
	if n := bytes.Count(source, []byte(m.before)); n != 1 {
		return "", fmt.Errorf("the code to replace occurs %d times", n)
	}
	dir, err = os.MkdirTemp(dir, "")
	if err != nil {
		return "", err
	}
	changed := filepath.Join(dir, "changed.go")
	if err = os.WriteFile(changed, bytes.Replace(source, []byte(m.before), []byte(m.after), 1), 0600); err != nil { //nolint:gosec // The run's own folder.
		return "", err
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {path: changed}})
	if err != nil {
		return "", err
	}
	name := filepath.Join(dir, "overlay.json")
	return name, os.WriteFile(name, overlay, 0600)
}
