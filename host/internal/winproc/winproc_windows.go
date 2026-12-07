// Package winproc reads what Windows reports about another process: its
// command line and the path of its image. The app's stale-core reaper and the
// broker's sweep of left-over capture cores both identify processes this way.
package winproc

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// errBadCommandLine is an answer whose lengths or pointer do not describe a
// string inside the buffer the query filled.
var errBadCommandLine = errors.New("the process's command line could not be read")

// CommandLine reads the command line of the process at pid through
// NtQueryInformationProcess(ProcessCommandLineInformation), which needs only
// PROCESS_QUERY_LIMITED_INFORMATION and reads no memory of the target. The
// answer is checked to lie within what was filled before it is read.
func CommandLine(pid int) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

	var size uint32
	err = windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, nil, 0, &size)
	if err != windows.STATUS_INFO_LENGTH_MISMATCH && err != windows.STATUS_BUFFER_TOO_SMALL {
		if err == nil {
			return "", errBadCommandLine
		}
		return "", err
	}
	headerSize := uint32(unsafe.Sizeof(windows.NTUnicodeString{}))
	// The command line and terminator follow the header. Its lengths are
	// 16-bit byte counts, so a larger result can't describe a command line.
	if size < headerSize || size > headerSize+1<<16 {
		return "", errBadCommandLine
	}
	buf := make([]byte, size)
	var used uint32
	if err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), size, &used); err != nil {
		return "", err
	}
	if used < headerSize || used > size {
		return "", errBadCommandLine
	}
	line := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
	base := uintptr(unsafe.Pointer(&buf[0]))
	start := uintptr(unsafe.Pointer(line.Buffer))
	if start < base+uintptr(headerSize) || start > base+uintptr(used) ||
		line.Length%2 != 0 || line.Length > line.MaximumLength || uintptr(line.Length) > base+uintptr(used)-start {
		return "", errBadCommandLine
	}
	s := windows.UTF16ToString(unsafe.Slice(line.Buffer, line.Length/2))
	runtime.KeepAlive(buf)
	return s, nil
}

// ImagePath is the full Win32 path of the executable the process at pid runs,
// as the system recorded it when the process was created: unlike the first
// word of its command line, not the process's to choose.
func ImagePath(pid int) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}
