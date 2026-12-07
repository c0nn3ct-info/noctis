//go:build windows

package app

import (
	"errors"
	"os"
	"os/exec"

	"noctis/internal/winjob"
)

type commandJob = *winjob.Job

// Keep the command in the console's group so it receives Ctrl+C directly.
func groupChild(*exec.Cmd) {}

// adoptGroup puts the command in a job that ends everything it started when
// it exits, except a process that asks to leave (CREATE_BREAKAWAY_FROM_JOB),
// as one that calls setsid leaves the group on unix. A launcher such as
// `cmd /c start app.exe` starts a program that does not ask: it is ended with
// the command.
func adoptGroup(cmd *exec.Cmd) (commandJob, func()) {
	job, _ := winjob.AdoptBreakaway(cmd.Process.Pid)
	return job, job.Close
}

// The console has already delivered Ctrl+C to the command.
func interruptGroup(*exec.Cmd) error { return nil }

// requestGroupInterrupt ends the command's job at once, with the exit code
// of a killed command. Windows has no Ctrl+C for one process tree on a shared
// console: GenerateConsoleCtrlEvent's group 0 reaches every process on it,
// the batch script that ran noctis, sibling sessions and the caller's
// harness among them. Ctrl+C typed in the command's own console stays the
// graceful path: the console delivers it to the command itself.
func requestGroupInterrupt(cmd *exec.Cmd, job commandJob) bool {
	_ = killGroup(cmd, job)
	return true
}

func killGroup(cmd *exec.Cmd, job commandJob) error {
	if job != nil {
		return job.Terminate()
	}
	err := cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func signalOf(exit *exec.ExitError) (int, bool) {
	return windowsExitSignal(uint32(exit.ExitCode()))
}
