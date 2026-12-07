//go:build unix

package app

import (
	"os/exec"
	"testing"
)

// A child ended by a signal exits 128 plus the signal, as a shell reports it.
// Windows has no such signal; its console-break status is TestWindowsConsoleExitCode.
func TestExitCodeOfASignal(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "kill -TERM $$")
	if err := cmd.Run(); exitCode(err) != 143 {
		t.Errorf("SIGTERM -> %d", exitCode(err))
	}
}
