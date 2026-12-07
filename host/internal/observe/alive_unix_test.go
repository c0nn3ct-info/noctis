//go:build !windows

package observe

import (
	"os"
	"testing"
)

func TestProcessAliveSinceIgnoresTimestampOnUnix(t *testing.T) {
	if !ProcessAliveSince(os.Getpid(), 1) {
		t.Fatal("the live PID was rejected for an old timestamp")
	}
	if ProcessAliveSince(-1, 1) {
		t.Fatal("a PID that is invalid was accepted")
	}
}
