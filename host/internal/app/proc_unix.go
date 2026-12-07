//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// groupChild puts the command in a process group of its own, so an interrupt
// can be passed to the whole of it and its leftovers ended together.
func groupChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

type commandJob struct{}

func adoptGroup(*exec.Cmd) (commandJob, func()) { return commandJob{}, func() {} }

func interruptGroup(cmd *exec.Cmd) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
}

// requestGroupInterrupt passes a stop request on as the same SIGINT a
// terminal's Ctrl+C would be; the command is left to end on its own.
func requestGroupInterrupt(cmd *exec.Cmd, _ commandJob) bool {
	_ = interruptGroup(cmd)
	return false
}

func killGroup(cmd *exec.Cmd, _ commandJob) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// signalOf reads the signal that ended a process.
func signalOf(exit *exec.ExitError) (int, bool) {
	if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return int(status.Signal()), true
	}
	return 0, false
}
