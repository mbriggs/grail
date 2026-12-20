package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestStartupFailure(t *testing.T) {
	if os.Getenv("GRAIL_TEST_STARTUP") == "1" {
		main()
		return
	}
	t.Setenv("GRAIL_TEST_STARTUP", "1")
	t.Setenv("GRAIL_ADDR", "127.0.0.1:invalid")
	if err := run(); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("expected the listen error, got %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	//nolint:gosec // Run only this test executable.
	out, err := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStartupFailure$").CombinedOutput()
	if err == nil || ctx.Err() != nil || !strings.Contains(string(out), "invalid") ||
		!strings.Contains(string(out), "guides stopped") || !strings.Contains(string(out), "error=") {
		t.Fatalf("%s: %v", out, err)
	}
}
