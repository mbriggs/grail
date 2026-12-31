//go:build !unix

package main

import (
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
)

func stopSignals() []os.Signal { return []os.Signal{os.Interrupt, syscall.SIGTERM} }

// Windows does not support os.Interrupt through Process.Signal. Only
// suppress an exit error when this supervisor successfully stopped the child.
func runChild(cmd *exec.Cmd) error {
	var stopped atomic.Bool
	cmd.Cancel = func() error {
		err := cmd.Process.Kill()
		stopped.Store(err == nil)
		return err
	}
	err := cmd.Run()
	if stopped.Load() {
		return nil
	}
	return err
}
