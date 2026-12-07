//go:build darwin || linux

package tun

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// Seams over the orphan sweep's signals: a test has no root core to kill.
// killPid sends SIGKILL; pidAlive is whether the pid still answers signal 0
// (EPERM is a process that exists).
var (
	killPid  = func(pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) }
	pidAlive = func(pid int) bool {
		err := syscall.Kill(pid, 0)
		return err == nil || errors.Is(err, syscall.EPERM)
	}
)

// The sweep reads ps (see psArgs in tun.go).
var (
	psArgs    = unixPSArgs
	orphansIn = psOrphans
)

// procAlive is whether the process still answers signal 0.
func procAlive(p *os.Process) bool { return p.Signal(syscall.Signal(0)) == nil }

// signalGroup signals the core's process group, and the process alone when it
// has none. A process already reaped is not an error: it is what was wanted.
func signalGroup(p *os.Process, sig syscall.Signal) {
	if err := syscall.Kill(-p.Pid, sig); err != nil {
		_ = p.Signal(sig)
	}
}

// sweepGroup SIGKILLs what is left of the core's group once the core itself is
// reaped. It is the group alone: the leader's pid is no longer the core's. A
// group with no member left is not signalled at all, since its id is then free
// for the system to hand out again.
func sweepGroup(p *os.Process) {
	if syscall.Kill(-p.Pid, 0) == nil {
		_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
	}
}

func infoOf(fi fs.FileInfo) CoreInfo {
	info := CoreInfo{
		Regular:  fi.Mode().IsRegular(),
		Symlink:  fi.Mode()&fs.ModeSymlink != 0,
		OwnerUID: -1,
		Mode:     fi.Mode(),
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		info.OwnerUID = int(st.Uid)
	}
	return info
}

// lstatCore reads a path's kind and owner without following a symlink.
func lstatCore(path string) (CoreInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return CoreInfo{}, err
	}
	return infoOf(fi), nil
}

// fstatCore reads the kind and owner of the file already open, so the rule is
// judged on the very file that is hashed.
func fstatCore(f *os.File) (CoreInfo, error) {
	fi, err := f.Stat()
	if err != nil {
		return CoreInfo{}, err
	}
	return infoOf(fi), nil
}

// openNoFollow opens the core for hashing, failing on a symlink instead of
// reading what it points at.
func openNoFollow(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("%s is a symlink", path)
	}
	return f, err
}

// EnsureCaptureDir makes the capture directory ready for Start, which hands it
// to the core's user. The first start leaves it that user's, and /run outlives
// a service restart, so an existing directory is accepted when root or uid owns
// it; anything else (a link, a file, a wider mode, a stranger's) is refused.
func EnsureCaptureDir(dir string, uid int) error {
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", dir, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing %s: it is a symlink", dir)
	}
	if !fi.IsDir() {
		return fmt.Errorf("refusing %s: not a directory", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != 0 && int(st.Uid) != uid {
		return fmt.Errorf("refusing %s: owned by uid %d, not root or the core's user %d", dir, st.Uid, uid)
	}
	if fi.Mode().Perm() != 0o700 || fi.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return fmt.Errorf("refusing %s: mode %v is not 0700", dir, fi.Mode())
	}
	return nil
}
