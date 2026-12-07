package main

import "errors"

// winElevation is what installing on Windows needs of the system: whether
// this console is elevated already, who the user is, and UAC's runas. A seam
// so the whole flow runs in tests on any host; elevate_windows.go is the real
// one.
type winElevation interface {
	// Elevated reports whether this process's token is elevated.
	Elevated() (bool, error)
	// UserSID is the SID of the user this process runs as.
	UserSID() (string, error)
	// RunAs starts program with args as an administrator (UAC asks), in a
	// hidden window, waits for it and returns its exit code;
	// errElevationCancelled when the user declines.
	RunAs(program string, args []string) (uint32, error)
}

var winElevate winElevation = systemElevation{}

// errElevationCancelled is UAC's prompt declined (ERROR_CANCELLED).
var errElevationCancelled = errors.New("administrator approval was declined")
