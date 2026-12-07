//go:build !windows

package observe

import (
	"errors"
	"syscall"
)

// ProcessAlive reports whether a PID names a running process. Signal 0 asks
// the kernel without touching the process; EPERM means it exists and belongs
// to somebody else.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// ProcessAliveSince uses the usual Unix liveness check.
func ProcessAliveSince(pid int, _ int64) bool { return ProcessAlive(pid) }
