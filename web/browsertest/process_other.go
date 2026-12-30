//go:build !unix

package browsertest

import "os/exec"

func ownGroup(*exec.Cmd) {}

// Windows can't interrupt another process.
func interrupt(cmd *exec.Cmd) { _ = cmd.Process.Kill() }

func endGroup(*exec.Cmd) {}

func interrupted(*exec.Cmd) bool { return true }
