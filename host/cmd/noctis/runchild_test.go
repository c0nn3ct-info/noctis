package main

import (
	"os"
	"runtime"
	"testing"

	"noctis/internal/testcore"
)

// childCommand is a `noctis run` test's command: the unix argv as written on unix,
// and on Windows, which has no /bin/sh, sleep or true, this test binary as the
// testcore child program that does the same (testcore.Child).
func childCommand(t *testing.T, unix []string, prog string, args ...string) []string {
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
