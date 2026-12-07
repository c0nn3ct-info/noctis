package tun

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestLinuxLstatCoreReadsOwner reads a root-owned file's owner.
func TestLinuxLstatCoreReadsOwner(t *testing.T) {
	info, err := lstatCore("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	if info.OwnerUID != 0 {
		t.Fatalf("owner = %d", info.OwnerUID)
	}
}

func TestLinuxRouteProbeIsIP(t *testing.T) {
	if firstExecutable([]string{"/usr/sbin/ip", "/usr/bin/ip", "/sbin/ip"}) == "" {
		t.Skip("no ip binary")
	}
	if _, ok := NewRouteProbe().(ipProbe); !ok {
		t.Fatalf("NewRouteProbe() = %T", NewRouteProbe())
	}
}

func TestLinuxCaptureCredentials(t *testing.T) {
	c := NewCapture("/bin/true", "", 960, 959, t.TempDir(), basicProbe(), nil).(*capture)
	cmd := exec.Command("/bin/true")
	c.prepare(cmd)
	a := cmd.SysProcAttr
	if a == nil || a.Credential == nil {
		t.Fatal("no credential")
	}
	if a.Credential.Uid != 960 || a.Credential.Gid != 959 || !reflect.DeepEqual(a.Credential.Groups, []uint32{959}) {
		t.Fatalf("credential %+v", a.Credential)
	}
	if !reflect.DeepEqual(a.AmbientCaps, []uintptr{unix.CAP_NET_ADMIN, unix.CAP_NET_RAW}) || !a.Setpgid {
		t.Fatalf("attr %+v", a)
	}
	if c.own == nil {
		t.Fatal("no ownership hook")
	}
}

func TestLinuxCaptureRefusesRoot(t *testing.T) {
	c := NewCapture("/bin/true", "", 0, 959, t.TempDir(), basicProbe(), func(*exec.Cmd) error {
		t.Error("starter ran")
		return nil
	})
	if _, err := c.Start([]byte(`{}`)); err == nil || !strings.Contains(err.Error(), "does not run as root") {
		t.Fatalf("err = %v", err)
	}
}

func TestLinuxCaptureRefusesUIDOutOfRange(t *testing.T) {
	for _, uid := range []int{-1, 65536} {
		c := NewCapture("/bin/true", "", uid, 959, t.TempDir(), basicProbe(), func(*exec.Cmd) error {
			t.Error("starter ran")
			return nil
		})
		if _, err := c.Start([]byte(`{}`)); err == nil || !strings.Contains(err.Error(), "outside 1-65535") {
			t.Fatalf("uid %d: err = %v", uid, err)
		}
	}
}

// The hook chowns the config by path inside a directory its new owner can
// write to; it must not follow a link swapped in for the file.
func TestLinuxOwnHookDoesNotFollowLinks(t *testing.T) {
	c := NewCapture("/bin/true", "", 960, 959, t.TempDir(), basicProbe(), nil).(*capture)
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(target)
	link := filepath.Join(base, "capture.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	var gotPath string
	var gotUID, gotGID int
	old := lchown
	lchown = func(p string, uid, gid int) error {
		gotPath, gotUID, gotGID = p, uid, gid
		return old(p, os.Getuid(), os.Getgid())
	}
	t.Cleanup(func() { lchown = old })
	if err := c.own(link); err != nil {
		t.Fatal(err)
	}
	if gotPath != link || gotUID != 960 || gotGID != 959 {
		t.Fatalf("lchown(%q, %d, %d)", gotPath, gotUID, gotGID)
	}
	after, _ := os.Stat(target)
	if !os.SameFile(before, after) || before.Mode() != after.Mode() {
		t.Fatal("target changed")
	}
}
