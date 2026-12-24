package runtimefs

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsDirectoryOwner(t *testing.T) {
	dir := t.TempDir()
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ownedByCurrentUser(dir, fi) {
		t.Fatalf("current user owns %s", dir)
	}
}

func ownerOf(t *testing.T, path string) *windows.SID {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	return owner
}

// EnsureDir creates every missing level itself, with a descriptor that names
// only the owner, the token's user: also when the process runs elevated,
// where Windows would make Administrators the owner, so an elevated first
// run does not leave the user's own directories to a group an unelevated run
// cannot pass as (review B1). The descriptor has no DACL, so the folder's
// rights are inherited as before. A directory that was already there keeps
// its owner (review F6 2).
func TestEnsureDirOwnsWhatItCreates(t *testing.T) {
	base := t.TempDir()
	before := ownerOf(t, base)
	dir := filepath.Join(base, "Noctis", "state")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	var made []string
	real := createDirectory
	swap(t, &createDirectory, func(path string, sa *windows.SecurityAttributes) error {
		made = append(made, path)
		if sa == nil || sa.SecurityDescriptor == nil {
			t.Fatalf("%s created with no descriptor", path)
		}
		owner, _, err := sa.SecurityDescriptor.Owner()
		if err != nil || owner == nil || !owner.Equals(user.User.Sid) {
			t.Errorf("%s: descriptor owner %v (%v), want %s", path, owner, err, user.User.Sid)
		}
		if _, _, err := sa.SecurityDescriptor.DACL(); !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
			t.Errorf("%s: the descriptor carries a DACL (%v)", path, err)
		}
		return real(path, sa)
	})
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(made) != fmt.Sprint([]string{filepath.Dir(dir), dir}) {
		t.Fatalf("created %v, want the two missing levels", made)
	}
	for _, d := range []string{filepath.Dir(dir), dir} {
		if owner := ownerOf(t, d); !owner.Equals(user.User.Sid) {
			t.Errorf("%s is owned by %s, want the token user %s", d, owner, user.User.Sid)
		}
		if why := private(t, d); why != "the DACL is inherited from the folder" {
			t.Errorf("%s: %s, want its folder's rights", d, why)
		}
	}
	if owner := ownerOf(t, base); !owner.Equals(before) {
		t.Errorf("the existing %s changed owner from %s to %s", base, before, owner)
	}
	// Existing all the way down: nothing is created.
	made = nil
	if err := EnsureDir(dir); err != nil || len(made) != 0 {
		t.Fatalf("%v, created %v", err, made)
	}
}

// administrators makes dir owned by Administrators, as an elevated mkdir of
// an earlier build left it, or skips: only an elevated process may.
func administrators(t *testing.T, dir string) *windows.SID {
	t.Helper()
	ba, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, ba, nil, nil, nil); err != nil {
		t.Skipf("cannot give %s to Administrators here: %v", dir, err)
	}
	return ba
}

// A level that exists, or that appears between the look and the create
// (another process's, or a link a redirected parent resolves to), is never
// modified: an Administrators-owned one keeps its owner, and only what this
// call itself created is the user's (review F6 2).
func TestEnsureDirLeavesAnExistingLevel(t *testing.T) {
	base := t.TempDir()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	pre := filepath.Join(base, "pre")
	if err := os.Mkdir(pre, 0o700); err != nil {
		t.Fatal(err)
	}
	ba := administrators(t, pre)
	if err := EnsureDir(pre); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(filepath.Join(pre, "leaf")); err != nil {
		t.Fatal(err)
	}
	if !ownerOf(t, pre).Equals(ba) {
		t.Fatalf("the existing %s changed owner to %s", pre, ownerOf(t, pre))
	}
	if !ownerOf(t, filepath.Join(pre, "leaf")).Equals(user.User.Sid) {
		t.Fatal("the created leaf is not the user's")
	}
	// It appears in the race: created by someone else, Administrators-owned.
	raced := filepath.Join(base, "raced")
	real := createDirectory
	swap(t, &createDirectory, func(path string, sa *windows.SecurityAttributes) error {
		if path == raced {
			if err := os.Mkdir(raced, 0o700); err != nil {
				t.Fatal(err)
			}
			administrators(t, raced)
			return windows.ERROR_ALREADY_EXISTS
		}
		return real(path, sa)
	})
	if err := EnsureDir(filepath.Join(raced, "leaf")); err != nil {
		t.Fatal(err)
	}
	if !ownerOf(t, raced).Equals(ba) {
		t.Fatalf("the raced %s changed owner to %s", raced, ownerOf(t, raced))
	}
	if !ownerOf(t, filepath.Join(raced, "leaf")).Equals(user.User.Sid) {
		t.Fatal("the leaf created under it is not the user's")
	}
}

// The rest by seams: a file in the way is not a directory; a target that
// refuses descriptors (no ACLs at all) gets the directory as is; any other
// failure is the caller's.
func TestEnsureDirCreateSeams(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(filepath.Join(file, "x")); err == nil {
		t.Fatal("created under a file")
	}
	raced := filepath.Join(base, "raced")
	real := createDirectory
	swap(t, &createDirectory, func(path string, sa *windows.SecurityAttributes) error {
		if path == raced {
			if err := os.WriteFile(raced, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return windows.ERROR_ALREADY_EXISTS
		}
		return real(path, sa)
	})
	if err := EnsureDir(filepath.Join(raced, "x")); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("a file raced in: %v", err)
	}
	var plain []string
	swap(t, &createDirectory, func(path string, sa *windows.SecurityAttributes) error {
		if sa != nil {
			return windows.ERROR_NOT_SUPPORTED
		}
		plain = append(plain, path)
		return real(path, nil)
	})
	fat := filepath.Join(base, "fat", "x")
	if err := EnsureDir(fat); err != nil || len(plain) != 2 {
		t.Fatalf("%v, created without a descriptor: %v", err, plain)
	}
	swap(t, &createDirectory, func(string, *windows.SecurityAttributes) error { return windows.ERROR_ACCESS_DENIED })
	if err := EnsureDir(filepath.Join(base, "denied")); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("err = %v, want access denied", err)
	}
}

// The owner check, by its seams: the user's own directory passes; one owned
// by Administrators passes for an administrator, elevated or by the linked
// token of a UAC-filtered one (which heals directories an elevated run of an
// earlier build left behind); anything else is refused.
func TestOwnerAnswers(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	ba, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	system, _ := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	cases := []struct {
		name            string
		owner           *windows.SID
		elevated, admin bool
		want            bool
	}{
		{"user", user.User.Sid, false, false, true},
		{"administrators, standard user", ba, false, false, false},
		{"administrators, elevated", ba, true, false, true},
		{"administrators, filtered administrator", ba, false, true, true},
		{"system, administrator", system, true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			swap(t, &pathOwner, func(string) (*windows.SID, error) { return tc.owner, nil })
			swap(t, &tokenIsAdmin, func() bool { return tc.elevated })
			swap(t, &linkedTokenIsAdmin, func() bool { return tc.admin })
			if got := ownedByCurrentUser(`C:\x`, nil); got != tc.want {
				t.Errorf("owned = %v, want %v", got, tc.want)
			}
		})
	}
	swap(t, &pathOwner, func(string) (*windows.SID, error) { return nil, windows.ERROR_ACCESS_DENIED })
	if ownedByCurrentUser(`C:\x`, nil) {
		t.Error("an unreadable owner passed")
	}
}

// ReplaceFile is MoveFileEx with REPLACE_EXISTING and WRITE_THROUGH: it
// replaces an existing target, and a missing source is a not-exist error, as
// os.Rename's is (Quarantine relies on that).
func TestReplaceFileWriteThrough(t *testing.T) {
	dir := t.TempDir()
	from, to := dir+`\new`, dir+`\target`
	if err := os.WriteFile(from, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFile(from, to); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(to); err != nil || string(b) != "new" {
		t.Fatalf("target %q, %v", b, err)
	}
	if err := ReplaceFile(from, to); !os.IsNotExist(err) {
		t.Fatalf("missing source: %v", err)
	}
}

// denyOnlyAdministrators is this process's token with Administrators turned
// into a deny-only group, as UAC filters an administrator's token. The VM the
// suite runs on has UAC off, so there is no filtered token to log on with.
func denyOnlyAdministrators(t *testing.T) windows.Token {
	t.Helper()
	var self windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_QUERY, &self); err != nil {
		t.Fatal(err)
	}
	defer self.Close()
	ba, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	disable := []windows.SIDAndAttributes{{Sid: ba}}
	var restricted windows.Token
	r, _, err := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(
		uintptr(self), 0, uintptr(len(disable)), uintptr(unsafe.Pointer(&disable[0])), 0, 0, 0, 0, uintptr(unsafe.Pointer(&restricted)))
	if r == 0 {
		t.Fatal("CreateRestrictedToken:", err)
	}
	t.Cleanup(func() { restricted.Close() })
	return restricted
}

// The B1 failure and its fix, end to end on one machine: an elevated run
// creates the directories, and a token where Administrators is deny-only
// (with no linked token to ask, as for a standard user) then checks them.
// A directory EnsureDir created passes; one an elevated mkdir left owned by
// Administrators is refused, which is what locked the user out before.
func TestEnsureDirAfterElevatedRun(t *testing.T) {
	if dir := os.Getenv("NOCTIS_OWNER_HELPER_DIR"); dir != "" {
		if tokenIsAdmin() {
			fmt.Println("admin")
			return
		}
		fmt.Println(ownedByCurrentUser(dir, nil))
		return
	}
	base := t.TempDir()
	plain := filepath.Join(base, "plain")
	if err := os.Mkdir(plain, 0o700); err != nil {
		t.Fatal(err)
	}
	ba, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if !ownerOf(t, plain).Equals(ba) {
		t.Skip("not elevated: this process creates directories owned by its user")
	}
	ensured := filepath.Join(base, "Noctis")
	if err := EnsureDir(ensured); err != nil {
		t.Fatal(err)
	}
	token := denyOnlyAdministrators(t)
	check := func(dir string) string {
		cmd := exec.Command(os.Args[0], "-test.run=^TestEnsureDirAfterElevatedRun$")
		cmd.Env = append(os.Environ(), "NOCTIS_OWNER_HELPER_DIR="+dir)
		cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token)}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("helper: %v\n%s", err, out)
		}
		return strings.Fields(string(out))[0]
	}
	if got := check(ensured); got != "true" {
		t.Errorf("the directory EnsureDir created: owned = %s, want true", got)
	}
	if got := check(plain); got != "false" {
		t.Errorf("an Administrators-owned directory: owned = %s, want false with no linked token", got)
	}
}

// private reports why path is not owner-only, or "": a protected DACL that
// lets in nobody but the user, SYSTEM and Administrators.
func private(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err.Error()
	}
	ctl, _, err := sd.Control()
	if err != nil {
		return err.Error()
	}
	if ctl&windows.SE_DACL_PROTECTED == 0 {
		return "the DACL is inherited from the folder"
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return fmt.Sprintf("no DACL (%v)", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for i := uint16(0); i < dacl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			return err.Error()
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user.User.Sid) && !sid.IsWellKnown(windows.WinLocalSystemSid) && !sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			return fmt.Sprintf("%s may open it", sid)
		}
	}
	return ""
}

// An owner-only write is private from the moment its temp file exists, not
// from a DACL change after it: a handle opened under the folder's inherited
// rights in between would keep its access (review B7). A shared write keeps
// the folder's rights.
func TestPrivateFromCreation(t *testing.T) {
	original := createTemp
	var seen []string
	swap(t, &createTemp, func(dir, pattern string, priv bool) (tempFile, error) {
		f, err := original(dir, pattern, priv)
		if err == nil {
			why := private(t, f.Name())
			if priv && why != "" {
				t.Errorf("the private temp file is not private when created: %s", why)
			}
			if !priv && why != "the DACL is inherited from the folder" {
				t.Errorf("a shared temp file: %q, want the folder's rights", why)
			}
			seen = append(seen, f.Name())
		}
		return f, err
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "backup.json")
	if err := WriteAtomic(path, []byte("secret"), FilePerm); err != nil {
		t.Fatal(err)
	}
	if why := private(t, path); why != "" {
		t.Errorf("the written file: %s", why)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "secret" {
		t.Errorf("contents %q, %v", b, err)
	}
	if err := WriteAtomic(filepath.Join(dir, "shared"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || !strings.HasPrefix(filepath.Base(seen[0]), ".backup.json.tmp") {
		t.Errorf("temp files: %q", seen)
	}
}

// A target with no ACLs that refuses a descriptor outright (some SMB and
// WebDAV servers) has nothing to protect the file with: the write still
// lands (review B4). FAT and exFAT ignore the descriptor without an error.
func TestPrivateWriteWhereDescriptorsAreRefused(t *testing.T) {
	original := createNew
	for _, refusal := range []error{windows.ERROR_NOT_SUPPORTED, windows.ERROR_INVALID_FUNCTION} {
		swap(t, &createNew, func(name string, sa *windows.SecurityAttributes) (windows.Handle, error) {
			if sa != nil {
				return windows.InvalidHandle, refusal
			}
			return original(name, sa)
		})
		path := filepath.Join(t.TempDir(), "export.json")
		if err := WriteAtomic(path, []byte("data"), FilePerm); err != nil {
			t.Fatalf("%v: %v", refusal, err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "data" {
			t.Errorf("%v: contents %q, %v", refusal, b, err)
		}
	}
	// Any other refusal is the write's error.
	swap(t, &createNew, func(string, *windows.SecurityAttributes) (windows.Handle, error) {
		return windows.InvalidHandle, windows.ERROR_ACCESS_DENIED
	})
	if err := WriteAtomic(filepath.Join(t.TempDir(), "f"), nil, FilePerm); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Errorf("err = %v, want access denied", err)
	}
}

// A handle without FILE_SHARE_DELETE, as an antivirus or os.Open holds one,
// refuses the replace and the removal for as long as it is open.
func TestReplaceAndRemoveWaitForAHeldFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.json")
	hold := func(p string, d time.Duration) (closed chan struct{}) {
		t.Helper()
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		closed = make(chan struct{})
		time.AfterFunc(d, func() { _ = f.Close(); close(closed) })
		return closed
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(path, "old")
	hold(path, 60*time.Millisecond)
	if err := WriteAtomic(path, []byte("new"), FilePerm); err != nil {
		t.Fatalf("replace under a passing handle: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Fatalf("read %q", b)
	}
	hold(path, 60*time.Millisecond)
	if err := RemoveFile(path); err != nil {
		t.Fatalf("remove under a passing handle: %v", err)
	}
	tree := filepath.Join(dir, "session")
	if err := os.Mkdir(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(tree, "config.json"), "{}")
	hold(filepath.Join(tree, "config.json"), 60*time.Millisecond)
	if err := RemoveTree(tree); err != nil {
		t.Fatalf("remove a directory under a passing handle: %v", err)
	}
	if _, err := os.Stat(tree); !os.IsNotExist(err) {
		t.Fatalf("the directory is still there: %v", err)
	}

	// One that stays is an error, after a bounded wait.
	defer func(d time.Duration) { heldFor = d }(heldFor)
	heldFor = 30 * time.Millisecond
	write(path, "old")
	closed := hold(path, 500*time.Millisecond)
	if err := WriteAtomic(path, []byte("new"), FilePerm); err == nil {
		t.Fatal("replaced a file that is held")
	}
	if err := RemoveFile(path); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("removing a file that is held: %v", err)
	}
	<-closed
	if b, _ := os.ReadFile(path); string(b) != "old" {
		t.Fatalf("a refused replace left %q", b)
	}
	// Absent is told at once, as os.Remove tells it.
	if err := RemoveFile(filepath.Join(dir, "none")); !os.IsNotExist(err) {
		t.Fatalf("removing what is not there: %v", err)
	}
}

// noctis's own readers do not stand in the way at all.
func TestAReaderDoesNotHoldTheFile(t *testing.T) {
	defer func(d time.Duration) { heldFor = d }(heldFor)
	heldFor = 0
	path := filepath.Join(t.TempDir(), "a.json")
	if err := WriteAtomic(path, []byte("one"), FilePerm); err != nil {
		t.Fatal(err)
	}
	f, err := openShared(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := RemoveFile(path); err != nil {
		t.Fatalf("remove while a reader has it open: %v", err)
	}
	if _, err := openShared(path); !os.IsNotExist(err) {
		t.Fatalf("opening what is gone: %v", err)
	}
	if _, err := openShared("a\x00b"); err == nil {
		t.Fatal("a name with a NUL opened")
	}
}
