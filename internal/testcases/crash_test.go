package testcases

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestCrashBarrier(t *testing.T) {
	const key = "GRAIL_TEST_CRASH_BARRIER"
	switch os.Getenv(key) {
	case "wait":
		t.Fatal(AwaitKill(t.Context()))
	case "return":
		return
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := AwaitKill(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := KillChild(ctx, t.Name(), key+"=wait"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := KillChild(t.Context(), t.Name(), key+"=return"); err == nil || !strings.Contains(err.Error(), "before checkpoint") {
		t.Fatal("accepted missing checkpoint", err)
	}
	if err := KillChild(t.Context(), t.Name(), key+"=wait"); err != nil {
		t.Fatal(err)
	}
}
