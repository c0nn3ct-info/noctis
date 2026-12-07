//go:build !windows

package tun

// Off Windows the kernel takes a TUN with the process that holds it, so a
// killed capture core leaves no adapter to remove.

// NewCaptureDeviceCleaner is nil: there is nothing to remove.
func NewCaptureDeviceCleaner() func() error { return nil }

// CaptureDeviceLeft is always "": no capture adapter outlives its core.
func CaptureDeviceLeft() (string, error) { return "", nil }
