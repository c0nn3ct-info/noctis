//go:build unix

package testcore

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("NOCTIS_TESTCORE_CHILD") == "1" {
		os.Exit(Main(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// A fake core whose parent is gone exits by itself. Its parent is the test
// binary running a session; a test run killed from outside (a timeout, Ctrl+C)
// cannot stop it, and before this it waited for a signal forever: two were
// found alive 37 hours after the run that started them.
func TestFakeCoreExitsWhenOrphaned(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"inbounds":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The shell starts the core in the background and exits at once, which
	// leaves the core orphaned.
	cmd := exec.Command("/bin/sh", "-c", `"$0" run -c "$1" >/dev/null 2>&1 & echo $!`, exe, cfg)
	cmd.Env = append(os.Environ(), "NOCTIS_TESTCORE_CHILD=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("pid %q: %v", out, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	deadline := time.Now().Add(10 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("the orphaned fake core %d is still running", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
