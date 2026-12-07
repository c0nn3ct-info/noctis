//go:build !windows

package engine

import (
	"os/exec"
	"syscall"
)

// containChild puts the core in a process group of its own, so a stop reaches
// whatever it spawned and a signal aimed at the owner's group does not reach
// it first.
func containChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

type childJob struct{}

func (s *Session) adoptChild(*exec.Cmd) func() { return func() {} }

// terminateChild asks the whole group to stop.
func terminateChild(cmd *exec.Cmd) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

// killChild ends the whole group outright.
func (s *Session) killChild() error {
	return syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
}
