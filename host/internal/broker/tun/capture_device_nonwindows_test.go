//go:build !windows

package tun

import "testing"

// Off Windows a TUN goes with the process that holds it: there is no adapter a
// killed core leaves, so nothing to clean and nothing reported.
func TestNoCaptureDeviceLeftOffWindows(t *testing.T) {
	if NewCaptureDeviceCleaner() != nil {
		t.Error("a cleaner for a device that cannot outlive its core")
	}
	if name, err := CaptureDeviceLeft(); name != "" || err != nil {
		t.Errorf("CaptureDeviceLeft = %q, %v", name, err)
	}
}
