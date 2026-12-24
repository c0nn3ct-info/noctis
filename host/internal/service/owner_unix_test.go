//go:build !windows

package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func notRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can chown to root; the refusal is for everybody else")
	}
}

func TestRootLinkRefusesWhatIsNotThere(t *testing.T) {
	if err := rootLink(filepath.Join(t.TempDir(), "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v", err)
	}
	notRoot(t)
	link := filepath.Join(t.TempDir(), "l")
	_ = os.Symlink("/", link)
	if err := rootLink(link); err == nil || !strings.Contains(err.Error(), "root does not own") {
		t.Errorf("a user's link: %v", err)
	}
}

// A directory the installer cannot hand to root is not used: the error is the
// system's refusal, and the directory is not reported as secured.
func TestSecureDirNeedsRoot(t *testing.T) {
	notRoot(t)
	dir := filepath.Join(t.TempDir(), "libexec")
	if err := secureDir(Layout{}, dir, 0o755); err == nil || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("err = %v", err)
	}
	// Under a file there is no directory to make at all.
	file := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(file, nil, 0o644)
	if err := secureDir(Layout{}, filepath.Join(file, "d"), 0o755); err == nil || errors.Is(err, fs.ErrPermission) {
		t.Errorf("under a file: %v", err)
	}
}

func TestOwnByAdminNeedsRoot(t *testing.T) {
	notRoot(t)
	p := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(p, nil, 0o644)
	if err := ownByAdmin(p); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("err = %v", err)
	}
	if err := trustState(filepath.Dir(p)); err == nil {
		t.Error("a user's state directory is trusted")
	}
	if err := rootAncestor(filepath.Dir(p)); err == nil {
		t.Error("a user's directory is a trusted ancestor")
	}
}

// The directories of a layout that moves things aside are made exclusively
// with the owner-only mode, and a made directory that is not root's is refused
// before anything is put in it.
func TestCreateManagedDirIsExclusive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "Noctis")
	if err := createManagedDir(Layout{}, p); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o700 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if err := createManagedDir(Layout{}, p); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a second make: %v", err)
	}
	if secureCore(p) != nil {
		t.Error("secureCore has nothing to do off Windows")
	}
}

func TestPrepareDirsRefusesWhatRootDoesNotOwn(t *testing.T) {
	notRoot(t)
	root := t.TempDir()
	t.Run("a fixed layout", func(t *testing.T) {
		lay := DarwinLayout(root)
		moved, err := prepareDirs(lay, nil)
		if err == nil || len(moved) != 0 || !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("moved %v, err = %v", moved, err)
		}
	})
	t.Run("a layout that moves directories aside", func(t *testing.T) {
		lay := DarwinLayout(t.TempDir())
		lay.MoveAside = true
		_ = os.MkdirAll(filepath.Dir(lay.Libexec), 0o755)
		_, err := prepareDirs(lay, nil)
		if err == nil || !strings.Contains(err.Error(), "not root's alone") {
			t.Fatalf("err = %v", err)
		}
	})
}

// A receipt or version a user could have planted is read by nobody: the
// install fails before it writes, at the first directory root does not own.
func TestInstallRefusesAUsersDirectory(t *testing.T) {
	m := newMachine(t)
	m.lay.SkipOwnerCheck = false
	_, err := Install(m, m.lay, m.input(501))
	if err == nil || !strings.Contains(err.Error(), "not root's alone") {
		t.Fatalf("err = %v", err)
	}
	if m.ranPrefix("launchctl") || exists(m.lay.Plist) {
		t.Errorf("the service was touched: %q", m.calls)
	}
}

// A receipt whose owner cannot be set never takes the place of the one before
// it: the next install would refuse a receipt that is not root's.
func TestSaveReceiptKeepsTheOldOneWhenItCannotBeOwned(t *testing.T) {
	notRoot(t)
	lay := Layout{Receipt: filepath.Join(t.TempDir(), "install.json")}
	if err := (Receipt{Version: "1.0.0"}).Save(lay.Receipt); err != nil {
		t.Fatal(err)
	}
	if err := saveReceipt(lay, Receipt{Version: "2.0.0"}); err == nil {
		t.Fatal("a receipt nobody but root may own was accepted")
	}
	if got, err := LoadReceipt(lay.Receipt); err != nil || got.Version != "1.0.0" {
		t.Errorf("receipt = %+v (%v)", got, err)
	}
	if exists(lay.Receipt + ".new") {
		t.Error("the half-made receipt was kept")
	}
}
