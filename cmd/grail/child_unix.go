//go:build unix

package main

import (
	"os"
	"os/exec"
	"syscall"
)

func runChild(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	err := cmd.Run()
	// Apps without a handler exit directly on the reload interrupt.
	if cmd.ProcessState != nil {
		if wait, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && wait.Signaled() && wait.Signal() == syscall.SIGINT {
			return nil
		}
	}
	return err
}
