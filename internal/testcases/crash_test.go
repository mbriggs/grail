package testcases

import (
	"bufio"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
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

// Leave the child idle long enough for the runtime to check for deadlock.
func TestDelayedKill(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := Reexec(ctx, "-test.run=^TestCrashBarrier$")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_CRASH_BARRIER=wait")
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(pipe)
	if !scanner.Scan() || scanner.Text() != checkpoint {
		t.Fatal("missing checkpoint", KillAndWait(cmd), scanner.Err())
	}
	time.Sleep(100 * time.Millisecond)
	if err = KillAndWait(cmd); err != nil {
		t.Fatal(err)
	}
}
