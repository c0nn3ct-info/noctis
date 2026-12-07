//go:build !windows

package systemproxy

func newWindowsBackend() Backend { return unsupported{goos: "windows"} }
