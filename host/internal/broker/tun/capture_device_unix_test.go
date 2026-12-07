//go:build unix

package tun

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The start removes a killed core's adapter before it looks for one in the way;
// a present one is the pre-check's to refuse, and any other failure fails it.
func TestCaptureStartClearsAStaleAdapterFirst(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	p := &fakeProbe{ifaces: []string{"lo", "eth0", "noctis0"}, via: "eth0"}
	c := testCapture(t, helperBinary(t), 4242, t.TempDir(), p, startAs("sleep", p, moveTo("noctis0")), group)
	captureIfaceName = func(n string) bool { return n == CaptureIface }
	c.clearStale = func() error {
		p.set(func(p *fakeProbe) { p.ifaces = []string{"lo", "eth0"} })
		return nil
	}
	iface, err := c.Start([]byte(`{}`))
	if err != nil {
		t.Fatalf("%v; log %q", err, c.Log())
	}
	t.Cleanup(func() { c.Stop() })
	if iface != "noctis0" {
		t.Fatalf("iface %q", iface)
	}

	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: noctis0's device", ErrCaptureDeviceInUse), "already exists"},
		{errors.New("removing noctis0's device: access denied"), "access denied"},
	} {
		p := &fakeProbe{ifaces: []string{"lo", "eth0", "noctis0"}, via: "eth0"}
		ran := false
		c := testCapture(t, helperBinary(t), 4242, t.TempDir(), p, func(*exec.Cmd) error { ran = true; return nil }, group)
		captureIfaceName = func(n string) bool { return n == CaptureIface }
		c.clearStale = func() error { return tc.err }
		if _, err := c.Start([]byte(`{}`)); err == nil || !strings.Contains(err.Error(), tc.want) || ran {
			t.Fatalf("err %v ran %v, want %q", err, ran, tc.want)
		}
	}
}
