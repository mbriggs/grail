package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestStartupFailure(t *testing.T) {
	if os.Getenv("GRAIL_TEST_STARTUP") == "1" {
		main()
		return
	}
	t.Setenv("GRAIL_TEST_STARTUP", "1")
	t.Setenv("GRAIL_SQLITE_PATH", filepath.Join(t.TempDir(), "missing.sqlite3"))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	out, err := testcases.Reexec(ctx, "-test.run=^TestStartupFailure$").CombinedOutput()
	if err == nil || ctx.Err() != nil || !strings.Contains(string(out), "missing") {
		t.Fatalf("%s: %v", out, err)
	}
}
