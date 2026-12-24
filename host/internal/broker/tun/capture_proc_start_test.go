//go:build unix

package tun

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The linux core never runs as root nor as an id outside 1-65535: the check
// comes before anything is written or started.
func TestCaptureRefusesARootCore(t *testing.T) {
	bin := helperBinary(t)
	for name, uid := range map[string]int{"root": 0, "too big": 70000, "negative": -1} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			c := testCapture(t, bin, 4242, dir, basicProbe(), func(*exec.Cmd) error { t.Error("the core was started"); return nil }, nil)
			c.refuseRoot, c.uid = true, uid
			_, err := c.Start([]byte(`{"cfg":1}`))
			if err == nil || !strings.Contains(err.Error(), "capture:") {
				t.Fatalf("err = %v", err)
			}
			if uid == 0 && !strings.Contains(err.Error(), "does not run as root") {
				t.Fatalf("the root refusal does not say why: %v", err)
			}
			noFile(t, dir)
		})
	}
}

// A leftover device that is still in use is no reason to refuse (the interface
// check that follows decides); any other failure of the cleanup stops the start.
func TestCaptureStaleDeviceCleanup(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	bin := helperBinary(t)

	dir := t.TempDir()
	c := testCapture(t, bin, 4242, dir, basicProbe(), func(*exec.Cmd) error { t.Error("the core was started"); return nil }, nil)
	c.clearStale = func() error { return errors.New("adapter stuck") }
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil || !strings.Contains(err.Error(), "capture: adapter stuck") {
		t.Fatalf("err = %v", err)
	}
	noFile(t, dir)

	dir = t.TempDir()
	p := basicProbe()
	c = testCapture(t, bin, 4242, dir, p, startAs("sleep", p, moveTo("utun7")), group)
	c.clearStale = func() error { return ErrCaptureDeviceInUse }
	if _, err := c.Start([]byte(`{"cfg":1}`)); err != nil {
		t.Fatalf("a device in use stopped the start: %v; log %q", err, c.Log())
	}
	t.Cleanup(func() { c.Stop() })
}

// The directory is handed over and then locked to 0700; if it cannot be, the
// core is not started.
func TestCaptureOwnedDirVanishes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")
	c := testCapture(t, helperBinary(t), 4242, dir, basicProbe(), func(*exec.Cmd) error { t.Error("the core was started"); return nil }, nil)
	c.own = func(string) error { return nil }
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil || !strings.Contains(err.Error(), "handing the capture directory") {
		t.Fatalf("err = %v", err)
	}
}

// A failed handover of the directory itself stops the start before the config
// is written.
func TestCaptureOwnFailsOnTheDir(t *testing.T) {
	dir := t.TempDir()
	c := testCapture(t, helperBinary(t), 4242, dir, basicProbe(), func(*exec.Cmd) error { t.Error("the core was started"); return nil }, nil)
	c.own = func(string) error { return errors.New("no chown") }
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil || !strings.Contains(err.Error(), "handing the capture directory") || !strings.Contains(err.Error(), "no chown") {
		t.Fatalf("err = %v", err)
	}
	noFile(t, dir)
}

func TestEnsureCaptureDirFailures(t *testing.T) {
	uid := os.Getuid()
	t.Run("parent missing", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "no", "capture")
		if err := EnsureCaptureDir(dir, uid); err == nil || !strings.Contains(err.Error(), "create "+dir) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("parent is a file", func(t *testing.T) {
		f := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(f, "capture")
		if err := EnsureCaptureDir(dir, uid); err == nil || !strings.Contains(err.Error(), "stat "+dir) {
			t.Fatalf("err = %v", err)
		}
	})
}
