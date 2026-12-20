package testcases

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Ruby runs a reference fixture without a shell.
func Ruby(ctx context.Context, args ...string) *exec.Cmd {
	return command(ctx, "ruby", args)
}

// Node runs a browser or protocol fixture.
func Node(ctx context.Context, args ...string) *exec.Cmd {
	return command(ctx, "node", args)
}

// GoCommand runs the Go tool in a fixture or generated application.
func GoCommand(ctx context.Context, args ...string) *exec.Cmd {
	return command(ctx, "go", args)
}

// GrailCommand runs a generated launcher. Set cmd.Dir to the application's root.
func GrailCommand(ctx context.Context, args ...string) *exec.Cmd {
	return command(ctx, "bin/grail", args)
}

// Reexec runs the current test binary as a child process.
func Reexec(ctx context.Context, args ...string) *exec.Cmd {
	path, err := os.Executable()
	cmd := command(ctx, path, args)
	if err != nil {
		cmd.Err = err
	}
	return cmd
}

// Bound the wait when a child inherits output pipes and outlives the fixture.
func command(ctx context.Context, program string, args []string) *exec.Cmd {
	// #nosec G204 -- Only the fixed test runners above select the executable.
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// Reference records which live dependency this test exercised. The
// verifier accepts only known missing dependencies, and none in CI's
// live run. An ordinary log line can never opt a test out.
func Reference(t *testing.T, variable string) string {
	t.Helper()
	path := os.Getenv(variable)
	if path == "" {
		t.Attr("grail.missing", variable)
		t.Skipf("set %s to run this comparison", variable)
	}
	t.Attr("grail.reference", variable)
	return path
}
