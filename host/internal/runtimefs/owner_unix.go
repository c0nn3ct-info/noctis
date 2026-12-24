//go:build !windows

package runtimefs

import (
	"os"
	"syscall"
)

// ownedByCurrentUser answers the question that matters for a private
// directory: could another account have put this here? A root-owned or
// stranger-owned path under our name is a trap, not a home.
func ownedByCurrentUser(_ string, fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		// An unfamiliar FileInfo (a test double, a fuse mount) cannot be
		// checked; refusing every such path would break more than it protects.
		return true
	}
	return int(st.Uid) == os.Getuid()
}

// makeDirs is os.MkdirAll at 0700: on unix a directory is owned by the uid
// that made it.
func makeDirs(dir string) error { return os.MkdirAll(dir, DirPerm) }

// ReplaceFile swaps the temp file in. POSIX rename over an existing name is atomic
// within a filesystem, which is why WriteAtomic keeps the temp file in the same
// directory as the target.
func ReplaceFile(from, to string) error { return os.Rename(from, to) }

// RemoveFile and RemoveTree are os.Remove and os.RemoveAll: an open file does
// not stand in the way of its removal here.
func RemoveFile(path string) error { return os.Remove(path) }
func RemoveTree(path string) error { return os.RemoveAll(path) }

// openShared is os.Open: a reader never holds up the file's owner here.
func openShared(path string) (*os.File, error) { return os.Open(path) }

// createTempFile has nothing to add on unix for a private file: its mode,
// set before anything is written, is the guard.
func createTempFile(dir, pattern string, _ bool) (tempFile, error) {
	return os.CreateTemp(dir, pattern)
}
