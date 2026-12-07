//go:build windows

package store

import "syscall"

// fileLock on Windows is the open handle itself: the file is opened with no
// sharing, so a second opener fails with ERROR_SHARING_VIOLATION. Closing the
// handle releases it, and so does the process dying — the same property the
// POSIX flock gives us.
//
// os.OpenFile cannot be used: it asks for FILE_SHARE_READ|FILE_SHARE_WRITE, so
// two of them would both succeed.
type fileLock struct{ h syscall.Handle }

const errSharingViolation = syscall.Errno(32) // ERROR_SHARING_VIOLATION

func acquire(path string) (*fileLock, bool, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, false, err
	}
	h, err := syscall.CreateFile(
		name,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0, // no sharing: this is the lock
		nil,
		syscall.OPEN_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		if err == errSharingViolation || err == syscall.ERROR_ACCESS_DENIED {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &fileLock{h: h}, true, nil
}

func (l *fileLock) release() { _ = syscall.CloseHandle(l.h) }
