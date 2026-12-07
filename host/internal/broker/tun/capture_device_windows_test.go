package tun

import (
	"strings"
	"testing"
)

// The lookups against the machine's own devices: an id no device has is not
// there and not present, and the capture's device reads without an error
// (the VM may or may not hold one; nothing is removed here).
func TestCaptureDeviceLookupsOnTheMachine(t *testing.T) {
	const none = `SWD\WINTUN\{00000000-0000-0000-0000-000000000000}`
	exists, present, err := findWintunDevice(none)
	if err != nil || exists || present {
		t.Fatalf("exists %v present %v err %v", exists, present, err)
	}
	if p, err := devnodePresent(none); err != nil || p {
		t.Fatalf("devnode present %v err %v", p, err)
	}
	if err := removeWintunDevice(none); err != nil {
		t.Fatalf("removing a device that is not there: %v", err)
	}
	id, err := CaptureDeviceLeft()
	if err != nil || id != "" && !strings.EqualFold(id, wintunInstanceID(CaptureIface)) {
		t.Fatalf("left %q err %v", id, err)
	}
	t.Logf("the capture's device: %q", id)
	// The live adapters: the one that routes is present.
	ads, err := listAdapters()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range ads {
		if a.Up && !adapterPresent(a, devnodePresent) {
			t.Errorf("an up adapter %q reads as not present", a.Alias)
		}
	}
}
