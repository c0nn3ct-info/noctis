package tun

import "testing"

// The rig's quick(t) forces tunBuilt on, which hid that Linux never had it set.
// This reads the variable as the broker binary sees it.
func TestTUNBuiltOnLinux(t *testing.T) {
	if !tunBuilt {
		t.Fatal("tunBuilt is false on linux: Manager.Start would answer unsupported")
	}
}
