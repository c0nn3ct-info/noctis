package tun

import (
	"errors"
	"testing"

	"noctis/internal/privileged"
)

// The stand-ins for a system with no capture say so in every call that would
// need one, and report nothing that could be mistaken for a working one.
func TestUnsupportedProbe(t *testing.T) {
	var p unsupportedProbe
	if via, err := p.DefaultVia(); via != "" || !errors.Is(err, privileged.ErrUnsupported) {
		t.Errorf("DefaultVia = %q, %v", via, err)
	}
	if ifs, err := p.Interfaces(); ifs != nil || !errors.Is(err, privileged.ErrUnsupported) {
		t.Errorf("Interfaces = %v, %v", ifs, err)
	}
	if p.Exists("utun9") {
		t.Error("an interface exists")
	}
	if p.IsCapture("utun9", true) {
		t.Error("an interface is the capture")
	}
}

func TestUnsupportedCapture(t *testing.T) {
	var c unsupportedCapture
	if iface, err := c.Start([]byte("{}")); iface != "" || !errors.Is(err, privileged.ErrUnsupported) {
		t.Errorf("Start = %q, %v", iface, err)
	}
	if err := c.Stop(); err != nil {
		t.Errorf("Stop: %v", err)
	}
	if err := c.Healthy(); !errors.Is(err, privileged.ErrUnsupported) {
		t.Errorf("Healthy: %v", err)
	}
	if c.Log() != "" {
		t.Errorf("Log = %q", c.Log())
	}
	// With no process there is no exit to wait for: the channel is closed.
	select {
	case err, ok := <-c.Exited():
		if ok || err != nil {
			t.Errorf("Exited sent %v", err)
		}
	default:
		t.Error("Exited is not closed")
	}
}
