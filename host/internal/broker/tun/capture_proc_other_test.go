//go:build !darwin && !linux && !windows

package tun

import (
	"errors"
	"testing"

	"noctis/internal/privileged"
)

func TestNewCaptureOffDarwinIsUnsupported(t *testing.T) {
	c := NewCapture("/opt/sing-box", "", 0, 4242, t.TempDir(), nil, nil)
	if _, err := c.Start([]byte(`{}`)); !errors.Is(err, privileged.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := c.Healthy(); !errors.Is(err, privileged.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, ok := <-c.Exited(); ok {
		t.Fatal("a value from a process that never ran")
	}
	if c.Log() != "" {
		t.Fatal("log")
	}
	if _, err := lstatCore("/bin/sh"); !errors.Is(err, privileged.ErrUnsupported) {
		t.Fatal(err)
	}
	p := NewRouteProbe()
	if _, err := p.DefaultVia(); !errors.Is(err, privileged.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := p.Interfaces(); !errors.Is(err, privileged.ErrUnsupported) || p.Exists("lo0") {
		t.Fatal(err)
	}
}
