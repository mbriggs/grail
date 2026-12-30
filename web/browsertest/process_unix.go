//go:build unix

package browsertest

import (
	"os"
	"os/exec"
	"syscall"
)

// ownGroup keeps Ctrl-C from the application, which stops after its test has let go of it.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func interrupt(cmd *exec.Cmd) { _ = cmd.Process.Signal(os.Interrupt) }

// endGroup kills what is left of the group.
func endGroup(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// interrupted says whether the interrupt ended a program that hadn't asked for it yet.
func interrupted(cmd *exec.Cmd) bool {
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGINT
}
