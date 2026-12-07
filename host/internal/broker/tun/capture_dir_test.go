//go:build unix

package tun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureCaptureDir(t *testing.T) {
	uid := os.Getuid()
	t.Run("missing is created 0700", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "capture")
		if err := EnsureCaptureDir(dir, uid); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%v %v", fi, err)
		}
	})
	t.Run("existing 0700 of the core user is fine", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "capture")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := EnsureCaptureDir(dir, uid); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("another owner is refused", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "capture")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if os.Getuid() == 0 {
			t.Skip("root owns it")
		}
		if err := EnsureCaptureDir(dir, uid+1); err == nil || !strings.Contains(err.Error(), "owned by") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a symlink is refused", func(t *testing.T) {
		base := t.TempDir()
		real := filepath.Join(base, "real")
		os.Mkdir(real, 0o700)
		link := filepath.Join(base, "capture")
		os.Symlink(real, link)
		if err := EnsureCaptureDir(link, uid); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("mode 0755 is refused", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "capture")
		os.Mkdir(dir, 0o700)
		os.Chmod(dir, 0o755)
		if err := EnsureCaptureDir(dir, uid); err == nil || !strings.Contains(err.Error(), "0700") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a regular file is refused", func(t *testing.T) {
		f := filepath.Join(t.TempDir(), "capture")
		os.WriteFile(f, nil, 0o700)
		if err := EnsureCaptureDir(f, uid); err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("err = %v", err)
		}
	})
}
