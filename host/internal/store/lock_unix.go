//go:build !windows

package store

import (
	"os"
	"syscall"
)

// fileLock is an advisory exclusive lock held for as long as the file handle
// is open. The kernel drops it when the process dies, which is the property
// that matters: a crash mid-update must not leave the store locked forever, and
// a lock built out of "does this file exist" would do exactly that.
type fileLock struct{ f *os.File }

// flock is a seam: an flock failure that is not "somebody else has it" is
// reachable (a filesystem with no lock support, a revoked descriptor) and not
// producible on demand.
var flock = syscall.Flock

func acquire(path string) (*fileLock, bool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		// EWOULDBLOCK means somebody else holds it; anything else is a real
		// failure and must not be retried in a loop.
		if err == syscall.EWOULDBLOCK || err == syscall.EAGAIN {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &fileLock{f: f}, true, nil
}

func (l *fileLock) release() {
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	_ = l.f.Close()
}
