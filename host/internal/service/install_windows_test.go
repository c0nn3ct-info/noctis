package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These run on the Windows VM, elevated (needAdmin).

// Review H5 on NTFS: a Libexec someone else made is moved aside and made
// afresh; in a trusted state directory, a child the users may write is moved
// aside and the rest is kept.
func TestPrepareDirsOnNTFS(t *testing.T) {
	needAdmin(t)
	lay := WindowsLayout(t.TempDir())
	// A directory made the ordinary way inherits the user's temp folder,
	// where the user has full control.
	if err := os.MkdirAll(lay.Libexec, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := secureDir(lay, lay.State, 0); err != nil {
		t.Fatal(err)
	}
	bad, good := filepath.Join(lay.State, "tun.json"), filepath.Join(lay.State, "good.json")
	for _, p := range []string{bad, good} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := ownByAdmin(p); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("icacls", bad, "/grant", "*S-1-5-32-545:(M)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v\n%s", err, out)
	}
	moved, err := prepareDirs(lay, nil)
	if err != nil {
		t.Fatal(err)
	}
	from := map[string]bool{}
	for _, m := range moved {
		from[m.From] = true
	}
	if len(moved) != 2 || !from[lay.Libexec] || !from[bad] {
		t.Fatalf("moved %+v", moved)
	}
	if exists(bad) || !exists(good) || !emptyDir(lay.Libexec) {
		t.Fatal("the wrong things were moved")
	}
	if err := leafTrust(lay, lay.Libexec); err != nil {
		t.Fatal(err)
	}
	if err := leafTrust(lay, lay.State); err != nil {
		t.Fatal(err)
	}
	// The name taken again between the check and the creation: refused,
	// nothing secured in place.
	if err := createManagedDir(lay, lay.Libexec); err == nil {
		t.Fatal("an existing directory was created again")
	}
}

// Review H2: the core carries SYSTEM and the administrators only.
func TestSecureCoreOnNTFS(t *testing.T) {
	needAdmin(t)
	lay := WindowsLayout(t.TempDir())
	if err := secureDir(lay, lay.Libexec, 0); err != nil {
		t.Fatal(err)
	}
	core := lay.CoreIn(lay.Libexec)
	if err := os.WriteFile(core, []byte("core"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ownByAdmin(core); err != nil {
		t.Fatal(err)
	}
	if err := secureCore(core); err != nil {
		t.Fatal(err)
	}
	s, err := readSecurity(core)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range s.ACEs {
		if a.SID != "S-1-5-18" && a.SID != "S-1-5-32-544" {
			t.Errorf("the core grants %s %#x", a.SID, a.Mask)
		}
	}
	if err := rootOnly(core); err != nil {
		t.Fatal(err)
	}
}

// TestRetireHelper is the running uninstaller of TestRetireSelfWhileRunning.
func TestRetireHelper(t *testing.T) {
	if os.Getenv("NOCTIS_RETIRE_HELPER") == "" {
		t.Skip("a helper process for TestRetireSelfWhileRunning")
	}
	time.Sleep(time.Minute)
}

// The claim the uninstall rests on: a running program's file can be renamed
// out of its directory, the directory then deleted, and the file scheduled
// for deletion at the next restart.
func TestRetireSelfWhileRunning(t *testing.T) {
	needAdmin(t)
	lay := WindowsLayout(t.TempDir())
	self := lay.BrokerIn(filepath.Join(lay.Libexec, "1.0.0-abc"))
	if err := os.MkdirAll(filepath.Dir(self), 0o755); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(self, data, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^TestRetireHelper$")
	cmd.Env = append(os.Environ(), "NOCTIS_RETIRE_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	time.Sleep(time.Second)
	if err := os.Remove(self); err == nil {
		t.Fatal("Windows deleted a running program's file; retiring it is not needed")
	}
	to, err := retireSelf(lay, self, time.Now())
	if err != nil || !strings.HasSuffix(to, ".pending-delete") || filepath.Dir(to) != filepath.Dir(lay.Libexec) {
		t.Fatalf("retire: %q, %v", to, err)
	}
	if err := os.RemoveAll(lay.Libexec); err != nil {
		t.Fatalf("Libexec with its uninstaller moved out: %v", err)
	}
	if err := scheduleDelete(to); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	_ = os.Remove(to)
}
