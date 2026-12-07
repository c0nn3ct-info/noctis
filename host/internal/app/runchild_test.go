package app

import (
	"os"
	"runtime"
	"testing"

	"noctis/internal/testcore"
)

// command is a run test's command: the unix argv as written on unix, and on
// Windows, which has no /bin/sh, sleep or true, this test binary as the
// testcore child program that does the same (testcore.Child).
func command(t *testing.T, unix []string, prog string, args ...string) []string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return unix
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return testcore.ChildCommand(exe, prog, args...)
}

func onWindows() bool { return runtime.GOOS == "windows" }

// skipOnWindows skips the rest of a test whose subject does not exist there.
func skipOnWindows(t *testing.T, reason string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("windows: " + reason)
	}
}
