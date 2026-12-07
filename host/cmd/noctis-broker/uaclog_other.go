//go:build !windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
)

// expectedLogPath is the --log argument as an absolute, clean path.
func expectedLogPath(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", errors.New("not an absolute path")
	}
	return filepath.Clean(p), nil
}

// openLogFile opens p for read and append, refusing a symlink in its last
// component (O_NOFOLLOW), and reads the facts from the descriptor. Only the
// Windows CLI uses --log; unix runs the broker through sudo on the terminal.
func openLogFile(p string) (*os.File, logFacts, error) {
	fd, err := syscall.Open(p, syscall.O_RDWR|syscall.O_APPEND|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, logFacts{}, errors.New("it is a link")
	}
	if err != nil {
		return nil, logFacts{}, err
	}
	f := os.NewFile(uintptr(fd), p)
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, logFacts{}, err
	}
	fa := logFacts{Regular: fi.Mode().IsRegular()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		fa.Links = uint64(st.Nlink)
		fa.Owner = strconv.FormatUint(uint64(st.Uid), 10)
	}
	if runtime.GOOS == "linux" {
		if fa.Path, err = os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd)); err != nil {
			_ = f.Close()
			return nil, logFacts{}, err
		}
	}
	if fa.Regular {
		head := make([]byte, logHead)
		n, err := f.ReadAt(head, 0)
		if err != nil && err != io.EOF {
			_ = f.Close()
			return nil, logFacts{}, err
		}
		fa.FirstLine = firstLine(head[:n])
	}
	return f, fa, nil
}
