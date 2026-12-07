package tun

import (
	"errors"
	"syscall"
)

// ErrWFPDenied is the filter engine refusing to list its filters to this
// process: enumeration needs an administrator, so an ordinary user's doctor
// cannot know how many of ours are in place.
var ErrWFPDenied = errors.New("listing the filters needs an administrator")

// wfpDenied reports an access refusal from the engine, in either of the forms
// it comes back as: the Win32 code, or the same code as an HRESULT.
// Untagged, so the rule is tested on every host; only Windows calls it.
func wfpDenied(err error) bool {
	return errors.Is(err, syscall.Errno(5)) || errors.Is(err, syscall.Errno(0x80070005))
}
