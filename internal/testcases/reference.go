package testcases

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Ruby runs a reference fixture without a shell. Bound the wait for output
// pipes in case a Ruby subprocess inherits them and outlives the comparison.
func Ruby(ctx context.Context, args ...string) *exec.Cmd {
	// #nosec G204 -- The interpreter is fixed. Test code supplies its load paths and script.
	cmd := exec.CommandContext(ctx, "ruby", args...)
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
