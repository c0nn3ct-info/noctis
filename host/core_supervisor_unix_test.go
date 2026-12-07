//go:build unix

package main

import (
	"strings"
	"syscall"
	"testing"
)

// withNoNewFDs runs fn with RLIMIT_NOFILE lowered so far that no new file
// descriptor (and thus no new socket) can be created, then restores the limit.
func withNoNewFDs(t *testing.T, fn func()) {
	t.Helper()
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatalf("getrlimit: %v", err)
	}
	low := lim
	low.Cur = 1 // only fd 0 would be permitted; it is taken, so opens fail
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &low); err != nil {
		t.Fatalf("setrlimit: %v", err)
	}
	defer func() {
		if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
			t.Fatalf("restore rlimit: %v", err)
		}
	}()
	fn()
}

func TestFreePortListenError(t *testing.T) {
	withNoNewFDs(t, func() {
		if _, err := freePort(); err == nil {
			t.Error("want listen error with exhausted fd limit")
		}
	})
}

func TestSupervisorStartPickPortError(t *testing.T) {
	stashVersionCache(t)
	notify, _ := collectNotify()
	// Locate succeeds (env + stat need no new fd) but freePort cannot bind.
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	sup := newSupervisor(notify)
	withNoNewFDs(t, func() {
		if _, err := sup.start(singBoxCore{}, socksConfig(nil)); err == nil || !strings.Contains(err.Error(), "pick port") {
			t.Errorf("want pick-port error, got %v", err)
		}
	})
}
