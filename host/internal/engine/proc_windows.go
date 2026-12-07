//go:build windows

package engine

import (
	"os/exec"
	"syscall"

	"noctis/internal/winjob"

	"golang.org/x/sys/windows"
)

type childJob = *winjob.Job

// A separate console group scopes CTRL_BREAK to the core's group.
func containChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

func (s *Session) adoptChild(cmd *exec.Cmd) func() {
	// If the environment disallows assigning a job, the core can still run.
	s.job, _ = winjob.Adopt(cmd.Process.Pid)
	return s.job.Close
}

func terminateChild(cmd *exec.Cmd) error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid))
}

func (s *Session) killChild() error {
	if s.job != nil {
		return s.job.Terminate()
	}
	return s.cmd.Process.Kill()
}
