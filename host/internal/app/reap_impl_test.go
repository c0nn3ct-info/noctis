//go:build !windows

package app

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestItoa(t *testing.T) {
	cases := map[int]string{0: "0", 7: "7", 42: "42", 1234: "1234", -5: "-5"}
	for n, want := range cases {
		if got := itoa(n); got != want {
			t.Errorf("itoa(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestCommandMentions(t *testing.T) {
	// This test binary's own command line contains "test"; it does not contain
	// a random token.
	if !commandMentions(os.Getpid(), "test") {
		t.Errorf("own command should mention 'test'")
	}
	if commandMentions(os.Getpid(), "zzz-not-in-any-command-xyz") {
		t.Errorf("matched a token that is not in the command")
	}
	// A dead pid has no command.
	if commandMentions(deadPID, "anything") {
		t.Errorf("a dead pid matched")
	}
}

func TestKillProcessGroup(t *testing.T) {
	// Spawn a child in its own group, then kill the group.
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if err := killProcessGroup(pid); err != nil {
		t.Fatalf("kill: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done: // reaped
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("child not killed by the group signal")
	}
}
