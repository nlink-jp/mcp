//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// ownGroup starts the child in its own process group, so a wrapper's child
// (a server behind npx or uvx) is killed with it.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Process.Kill()
	}
}
