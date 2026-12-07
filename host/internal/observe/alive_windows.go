//go:build windows

package observe

import (
	"encoding/binary"
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ProcessAlive reports whether a PID names a running process.
func ProcessAlive(pid int) bool {
	return ProcessAliveSince(pid, 0)
}

// ProcessAliveSince rules out a PID whose creation postdates the owner record.
//
// The creation time comes from the system's process list, which needs no
// handle to the process: a standard user may not open a LocalSystem service
// or another user's process, and after a reboot those are exactly the PIDs a
// dead owner's is most likely to be reused by. A process the user cannot open
// and whose record has no start time stays alive: it may be the user's own
// owner running elevated.
func ProcessAliveSince(pid int, startedAt int64) bool {
	if pid <= 0 || uint64(pid) > 1<<32-1 {
		return false
	}
	created, found, err := listedCreateTime(uint32(pid))
	if err != nil {
		return openedAliveSince(uint32(pid), startedAt)
	}
	if !found {
		return false
	}
	if startedAt != 0 && createdAfter(created, startedAt) {
		return false
	}
	// The list may still name a process that has exited while somebody holds
	// a handle to it; ask the process itself when this token may. A denied
	// open keeps the list's answer.
	h, err := openProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	if !stillActive(h) {
		return false
	}
	// The listed process may have exited and its PID gone to another one
	// between the list and the open (review F6 9): the handle's own creation
	// time is checked too. Times that cannot be read keep the list's answer.
	if startedAt != 0 {
		var creation, exit, kernel, user windows.Filetime
		if processTimes(h, &creation, &exit, &kernel, &user) == nil && createdAfter(creation, startedAt) {
			return false
		}
	}
	return true
}

// openedAliveSince is the answer from a handle to the process, for when the
// process list cannot be read.
func openedAliveSince(pid uint32, startedAt int64) bool {
	h, err := openProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	if !stillActive(h) {
		return false
	}
	if startedAt == 0 {
		return true
	}
	var creation, exit, kernel, user windows.Filetime
	if err := processTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return true
	}
	return !createdAfter(creation, startedAt)
}

func stillActive(h windows.Handle) bool {
	const stillActive = 259
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == stillActive
}

// createdAfter: owners store Unix seconds. Allow for the record's precision
// and for small clock differences before treating a later creation as PID
// reuse.
func createdAfter(creation windows.Filetime, startedAt int64) bool {
	createdAt := time.Unix(0, creation.Nanoseconds())
	return createdAt.After(time.Unix(startedAt, 0).Add(2 * time.Second))
}

// Seams: the tests deny the open as a standard user is denied, fail the
// process list query, and stand in a process created later than the list's.
var (
	openProcess    = windows.OpenProcess
	queryProcesses = systemProcesses
	processTimes   = windows.GetProcessTimes
)

// listedCreateTime finds pid in the system's process list.
func listedCreateTime(pid uint32) (windows.Filetime, bool, error) {
	buf, err := queryProcesses()
	if err != nil {
		return windows.Filetime{}, false, err
	}
	created, found, err := findProcessEntry(buf, pid)
	if err != nil || !found {
		return windows.Filetime{}, found, err
	}
	return windows.Filetime{LowDateTime: uint32(created), HighDateTime: uint32(uint64(created) >> 32)}, true, nil
}

// systemProcesses reads SystemProcessInformation, growing the buffer while
// the list outgrows it.
func systemProcesses() ([]byte, error) {
	size := uint32(512 << 10)
	for range 8 {
		buf := make([]byte, size)
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &need)
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			// Processes start between the calls: leave room for them.
			size = max(size*2, need+need/4)
			continue
		}
		if err != nil {
			return nil, err
		}
		if need > 0 && need < size {
			buf = buf[:need]
		}
		return buf, nil
	}
	return nil, windows.STATUS_INFO_LENGTH_MISMATCH
}

var errMalformed = errors.New("malformed process list")

// Offsets into SYSTEM_PROCESS_INFORMATION. The fields are read as bytes, not
// through a struct copy, so a record's pointers never pass for Go pointers.
var (
	spiNext   = unsafe.Offsetof(windows.SYSTEM_PROCESS_INFORMATION{}.NextEntryOffset)
	spiCreate = unsafe.Offsetof(windows.SYSTEM_PROCESS_INFORMATION{}.CreateTime)
	spiPID    = unsafe.Offsetof(windows.SYSTEM_PROCESS_INFORMATION{}.UniqueProcessID)
	spiSize   = unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{})
)

// findProcessEntry walks a SystemProcessInformation buffer for pid and
// returns its CreateTime (a FILETIME count).
func findProcessEntry(buf []byte, pid uint32) (int64, bool, error) {
	for off := 0; ; {
		if len(buf)-off < int(spiSize) {
			return 0, false, errMalformed
		}
		e := buf[off:]
		if readUintptr(e[spiPID:]) == uint64(pid) {
			return int64(binary.LittleEndian.Uint64(e[spiCreate:])), true, nil
		}
		next := binary.LittleEndian.Uint32(e[spiNext:])
		if next == 0 {
			return 0, false, nil
		}
		off += int(next)
	}
}

func readUintptr(b []byte) uint64 {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		return binary.LittleEndian.Uint64(b)
	}
	return uint64(binary.LittleEndian.Uint32(b))
}
