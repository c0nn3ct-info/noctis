//go:build !darwin && !linux

package tun

// realRunner is nil off darwin and linux: there is no pfctl to run.
func realRunner() Runner { return nil }
