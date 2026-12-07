package main

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

// fakeCores holds the Windows fake cores: one directory per version, made once
// per test process, each a hard link to one copy of the test binary. Not
// t.TempDir: Windows cannot remove an image a core that is still exiting has
// mapped, and a test's cleanup would fail on it. Not a link to the test binary
// itself: no name of a running image can be removed, and this one runs until
// TestMain removes the lot.
var fakeCores struct {
	sync.Mutex
	dir       string
	master    string
	byVersion map[string]string
}

// fakeCoreBin is the test binary under the name fake-core.exe, which TestMain
// takes for fake-core mode (Windows runs no shell script as a core). The
// version it answers sits beside it in fake-core.exe.version.
func fakeCoreBin(t *testing.T, version string) string {
	t.Helper()
	fakeCores.Lock()
	defer fakeCores.Unlock()
	if p, ok := fakeCores.byVersion[version]; ok {
		return p
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if fakeCores.dir == "" {
		if fakeCores.dir, err = os.MkdirTemp("", "noctis-fake-cores-"); err != nil {
			t.Fatalf("fake cores: %v", err)
		}
		fakeCores.byVersion = map[string]string{}
		fakeCores.master = filepath.Join(fakeCores.dir, "master.exe")
		if err := copyExe(exe, fakeCores.master); err != nil {
			t.Fatalf("fake core: %v", err)
		}
	}
	dir := filepath.Join(fakeCores.dir, strconv.Itoa(len(fakeCores.byVersion)))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("fake core: %v", err)
	}
	path := filepath.Join(dir, fakeCoreName)
	if err := os.Link(fakeCores.master, path); err != nil {
		if err := copyExe(fakeCores.master, path); err != nil {
			t.Fatalf("fake core: %v", err)
		}
	}
	if err := os.WriteFile(path+".version", []byte(version), 0o600); err != nil {
		t.Fatalf("fake core version: %v", err)
	}
	fakeCores.byVersion[version] = path
	return path
}

// removeFakeCores is best-effort: a core some test left running keeps its image.
func removeFakeCores() {
	fakeCores.Lock()
	defer fakeCores.Unlock()
	if fakeCores.dir != "" {
		_ = os.RemoveAll(fakeCores.dir)
	}
}

func copyExe(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}
