package main

import (
	"os"
	"runtime"
	"testing"
)

// TestMain reads --owner as a uid on Windows too. Almost every test here models
// a unix service and names its owners by uid; the Windows owner rules have
// tests of their own, which set ownerGOOS themselves.
func TestMain(m *testing.M) {
	if runtime.GOOS == "windows" {
		ownerGOOS = "linux"
	}
	os.Exit(m.Run())
}
