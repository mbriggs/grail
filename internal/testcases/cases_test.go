package testcases

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"go.uber.org/goleak"
)

func TestCaseBounds(t *testing.T) {
	if mode := os.Getenv("GRAIL_CASE_FIXTURE"); mode != "" {
		run := Expect(t, 2)
		run("one", func(*testing.T) {})
		if mode != "omit" {
			run(mode, func(*testing.T) {})
		}
		return
	}
	for mode, want := range map[string]string{"omit": "registered 1 distinct cases", "one": "duplicate case", "two": ""} {
		cmd := Reexec(t.Context(), "-test.run=^TestCaseBounds$/one")
		cmd.Env = append(os.Environ(), "GRAIL_CASE_FIXTURE="+mode)
		out, err := cmd.CombinedOutput()
		if (err == nil) != (want == "") || !strings.Contains(string(out), want) {
			t.Errorf("%s: %v %s", mode, err, out)
		}
	}
}

func TestReferenceCommand(t *testing.T) {
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func(context.Context, ...string) *exec.Cmd{
		"ruby": Ruby, "node": Node, "go": GoCommand, "bin/grail": GrailCommand, current: Reexec,
	} {
		cmd := run(t.Context(), "path with spaces", "one argument")
		if cmd.WaitDelay <= 0 || !slices.Equal(cmd.Args, []string{name, "path with spaces", "one argument"}) {
			t.Errorf("%s: delay %s, arguments %q", name, cmd.WaitDelay, cmd.Args)
		}
	}
}

func TestCleanShutdown(t *testing.T) {
	if code := finish(0, goleak.IgnoreCurrent(), descriptors(), nil); code != 0 {
		t.Fatalf("clean shutdown returned %d", code)
	}
}

func TestFailedShutdown(t *testing.T) {
	cleaned := false
	if code := finish(23, goleak.IgnoreCurrent(), 0, func() { cleaned = true }); code != 23 || !cleaned {
		t.Fatal(code, cleaned)
	}
	if checkDescriptors(-1) != nil {
		t.Fatal("unsupported descriptor check failed")
	}
	before := descriptors()
	if before < 0 {
		return
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	if closeErr := writer.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	failure := checkDescriptors(before)
	if failure == nil {
		t.Fatal("leaked pipe accepted")
	}
	if want := fmt.Sprintf("%d:p", reader.Fd()); !strings.Contains(failure.Error(), want) {
		t.Fatalf("missing open pipe %s in %v", want, failure)
	}
}

func TestInitialDescriptors(t *testing.T) {
	for _, first := range []int{5, 7} {
		samples := []int{first, 6, 6}
		before, err := initialDescriptors(func() int {
			n := samples[0]
			samples = samples[1:]
			return n
		})
		if err != nil || before != 6 {
			t.Fatalf("first sample %d: baseline %d, error %v", first, before, err)
		}
	}
	n := 0
	if _, err := initialDescriptors(func() int { n++; return n }); err == nil {
		t.Fatal("accepted unstable descriptor baseline")
	}
}
