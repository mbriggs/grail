//go:build unix

package job

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Starting a program for each try is expensive, so a child that fails at its start waits
// longer, however long that and its cleanup take.
func TestChildRestartWaits(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		script string
		fails  time.Duration
	}{
		"at once":             {"#!/bin/sh\nexit 1\n", 0},
		"slowly":              {"#!/bin/sh\nsleep 5\nexit 1\n", maxBackoff},
		"with a slow cleanup": {"#!/bin/sh\nprintf '\\001' >&4\nexec 4>&-\nsleep 5\nexit 1\n", maxBackoff},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "child")
			check(t, os.WriteFile(path, []byte(c.script), 0o700)) //nolint:gosec // The test runs it.
			const delay = 300 * time.Millisecond
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var exits []time.Time
			ctx = WithObserver(ctx, func(_ context.Context, e Event) {
				if e.Kind != ChildExited {
					return
				}
				if exits = append(exits, time.Now()); len(exits) == 3 {
					stop()
				}
			})
			s := ExecSupervisor{Supervisor: testSupervisor(t, delay), BootTimeout: time.Minute, ShutdownTimeout: time.Second}
			s.watch(ctx, nil, fakeProcesses{}, path, "group", Process{name: "one"})
			if len(exits) != 3 {
				t.Fatalf("started %d times", len(exits))
			}
			if got := exits[2].Sub(exits[1]) - c.fails; got < 2*delay {
				t.Errorf("the second wait was %v, want %v", got, 2*delay)
			}
		})
	}
}
