//go:build !windows

package service

import (
	"fmt"
	"os"
	"syscall"
)

// rootOnly fails unless a path is owned by root and writable by nobody else.
func rootOnly(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: no ownership to read", path)
	}
	if st.Uid != 0 || fi.Mode().Perm()&0o022 != 0 || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not root's alone (uid %d, mode %v); refusing to install under it", path, st.Uid, fi.Mode())
	}
	return nil
}

// rootLink fails unless root owns a symlink. Its mode means nothing; who owns
// it decides who can point it elsewhere.
func rootLink(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 {
		return fmt.Errorf("%s is a symlink root does not own; refusing to install under it", path)
	}
	return nil
}

// rootAncestor is rootOnly on unix: a directory on the way is held to the same
// rule as the installer's own, because a user who can write a directory can
// rename what is in it.
func rootAncestor(path string) error { return rootOnly(path) }

// isLink reports a symlink.
func isLink(fi os.FileInfo) bool { return fi.Mode()&os.ModeSymlink != 0 }

// secureDir makes one of the installer's directories, root's with mode.
func secureDir(_ Layout, path string, mode os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	if err := os.Lchown(path, 0, 0); err != nil {
		return err
	}
	return rootOnly(path)
}

// trustState is rootOnly: the service's own check on unix judges the same owner
// and mode.
func trustState(path string) error { return rootOnly(path) }

// ownByAdmin gives root what the installer made.
func ownByAdmin(path string) error { return os.Chown(path, 0, 0) }

// These serve only the Windows layout (Exe ".exe", MoveAside), which tests
// on this host drive with fakes.
func createManagedDir(_ Layout, path string) error { return os.Mkdir(path, 0o700) }
func secureCore(string) error                      { return nil }

// scheduleDelete has no unix use: unix deletes a running program's file.
var scheduleDelete = func(path string) error {
	return fmt.Errorf("deleting %s at the next restart is a Windows mechanism", path)
}
