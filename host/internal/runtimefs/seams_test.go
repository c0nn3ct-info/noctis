package runtimefs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The guards below are reachable in production and not on demand: a directory
// that vanishes between mkdir and stat, a filesystem that refuses chmod, a disk
// that fills up between the write and the fsync. Each is driven through the
// seam its production path already goes through.

var errBoom = errors.New("boom")

// swap replaces a seam for the duration of one test.
func swap[T any](t *testing.T, target *T, value T) {
	t.Helper()
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

func TestEnsureDirStatError(t *testing.T) {
	swap(t, &lstat, func(string) (os.FileInfo, error) { return nil, errBoom })
	err := EnsureDir(t.TempDir())
	if err == nil || !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want the stat failure", err)
	}
}

func TestEnsureDirForeignOwner(t *testing.T) {
	swap(t, &ownerCheck, func(string, os.FileInfo) bool { return false })
	err := EnsureDir(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "another user") {
		t.Fatalf("err = %v, want an ownership refusal", err)
	}
}

// A loose directory on a filesystem that will not tighten it is an error, not a
// silently world-readable store.
func TestEnsureDirChmodError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows: EnsureDir tightens no mode there; the directory is private by the profile's ACL and its owner is checked (TestEnsureDirForeignOwner)")
	}
	dir := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	swap(t, &chmod, func(string, os.FileMode) error { return errBoom })
	if err := EnsureDir(dir); !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want the chmod failure", err)
	}
}

// scriptedTemp is a tempFile that fails one chosen step.
type scriptedTemp struct {
	name                                  string
	chmodErr, writeErr, syncErr, closeErr error
	closed                                bool
}

func (f *scriptedTemp) Name() string                { return f.name }
func (f *scriptedTemp) Chmod(os.FileMode) error     { return f.chmodErr }
func (f *scriptedTemp) Write(b []byte) (int, error) { return len(b), f.writeErr }
func (f *scriptedTemp) Sync() error                 { return f.syncErr }
func (f *scriptedTemp) Close() error                { f.closed = true; return f.closeErr }

func TestWriteAtomicFailureStages(t *testing.T) {
	cases := []struct {
		name string
		file *scriptedTemp
		want string
	}{
		{"chmod", &scriptedTemp{chmodErr: errBoom}, "chmod"},
		{"write", &scriptedTemp{writeErr: errBoom}, "write"},
		{"sync", &scriptedTemp{syncErr: errBoom}, "sync"},
		{"close", &scriptedTemp{closeErr: errBoom}, "close"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "store.json")
			tc.file.name = filepath.Join(dir, ".store.json.tmp1")
			swap(t, &createTemp, func(string, string, bool) (tempFile, error) { return tc.file, nil })
			err := WriteAtomic(path, []byte("x"), FilePerm)
			if err == nil || !errors.Is(err, errBoom) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a %s failure", err, tc.want)
			}
			// Whatever failed, the target keeps its previous state: absent.
			if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
				t.Errorf("target exists after a failed write: %v", statErr)
			}
			// Everything but the close failure closes the handle it opened.
			if tc.name != "close" && !tc.file.closed {
				t.Error("temp file left open")
			}
		})
	}
}

func TestWriteAtomicCreateError(t *testing.T) {
	swap(t, &createTemp, func(string, string, bool) (tempFile, error) { return nil, errBoom })
	if err := WriteAtomic(filepath.Join(t.TempDir(), "f"), nil, FilePerm); !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want the create failure", err)
	}
}

// A rename that fails leaves the old contents in place; the caller must see the
// error rather than a half-applied replacement.
func TestWriteAtomicReplaceError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store.json")
	if err := os.WriteFile(path, []byte("old"), FilePerm); err != nil {
		t.Fatal(err)
	}
	swap(t, &replaceFile, func(string, string) error { return errBoom })
	if err := WriteAtomic(path, []byte("new"), FilePerm); !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want the replace failure", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Errorf("contents = %q, want the previous file untouched", got)
	}
}

// notDir is a FileInfo for a path that stopped being a directory between the
// mkdir and the stat — a race another process can win.
type notDir struct{ fakeInfo }

func (notDir) Mode() os.FileMode { return 0o600 }
func (notDir) IsDir() bool       { return false }

func TestEnsureDirRaceToNonDirectory(t *testing.T) {
	swap(t, &lstat, func(string) (os.FileInfo, error) { return notDir{}, nil })
	err := EnsureDir(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("err = %v, want a not-a-directory refusal", err)
	}
}
