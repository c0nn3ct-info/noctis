//go:build windows

package app

import (
	"strings"

	"noctis/internal/winproc"

	"golang.org/x/sys/windows"
)

// A stale core's job handle is no longer available to this process.
func killProcessGroup(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

func commandMentions(pid int, token string) bool {
	if token == "" {
		return false
	}
	line, err := winproc.CommandLine(pid)
	return err == nil && strings.Contains(line, token)
}
