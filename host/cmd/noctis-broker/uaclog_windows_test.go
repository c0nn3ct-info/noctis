//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// fileOwner is the SID that owns p, as the file system says.
func fileOwner(t *testing.T, p string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	o, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	return o.String()
}

// The Windows reader on NTFS (reviews C2, B6): the CLI's file passes, also
// named through an 8.3 temp folder; a junction in a parent folder, a second
// name, a symlink as the file, another owner and another token do not.
func TestOpenLogOnWindows(t *testing.T) {
	tok := strings.Repeat("ab", 32)
	real := t.TempDir()
	p := filepath.Join(real, "broker.log")
	if err := os.WriteFile(p, []byte(tok+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	owner := fileOwner(t, p)
	t.Logf("temp %s, owner %s", real, owner)

	f, err := openLog(p, tok, owner)
	if err != nil {
		t.Fatalf("the CLI's own file: %v", err)
	}
	if _, err := f.WriteString("said\r\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if b, _ := os.ReadFile(p); string(b) != tok+"\r\nsaid\r\n" {
		t.Fatalf("the log is %q", b)
	}

	if _, err := openLog(p, strings.Repeat("cd", 32), owner); err == nil || !strings.Contains(err.Error(), "token") {
		t.Errorf("another token: %v", err)
	}
	if _, err := openLog(p, tok, "S-1-5-18"); err == nil || !strings.Contains(err.Error(), "owned by") {
		t.Errorf("another owner: %v", err)
	}

	// A junction in a parent folder: the path names one place, the handle
	// resolves to another.
	j := filepath.Join(t.TempDir(), "j")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", j, real).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
	if _, err := openLog(filepath.Join(j, "broker.log"), tok, owner); err == nil || !strings.Contains(err.Error(), "resolves to") {
		t.Errorf("through a junction: %v", err)
	}

	// The file as a symbolic link to the real one.
	s := filepath.Join(t.TempDir(), "sym.log")
	if err := os.Symlink(p, s); err != nil {
		t.Logf("no symlink: %v", err)
	} else if _, err := openLog(s, tok, owner); err == nil || !strings.Contains(err.Error(), "a link") {
		t.Errorf("a symlink: %v", err)
	}

	// A second name for the same file.
	if err := os.Link(p, filepath.Join(real, "second.log")); err != nil {
		t.Fatal(err)
	}
	if _, err := openLog(p, tok, owner); err == nil || !strings.Contains(err.Error(), "2 names") {
		t.Errorf("a hard link: %v", err)
	}
}

// The 8.3 short form of a folder names the same file as its long form.
func TestExpectedLogPathExpandsShortNames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a long folder name")
	_ = os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, "broker.log")
	_ = os.WriteFile(p, nil, 0o600)
	u, _ := windows.UTF16PtrFromString(p)
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(u, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Skipf("no short names: %v", err)
	}
	short := windows.UTF16ToString(buf[:n])
	if short == p {
		t.Skip("8.3 names are off on this volume")
	}
	long, err := expectedLogPath(short)
	if err != nil {
		t.Fatal(err)
	}
	full, _ := expectedLogPath(p)
	if !strings.EqualFold(long, full) || strings.Contains(long, "~") {
		t.Fatalf("%s expanded to %s, want %s", short, long, full)
	}
}
