//go:build !windows

package app

import (
	"os/exec"
	"strings"
	"syscall"
)

// killProcessGroup ends the core's process group. The engine starts a core as
// its own group leader (Setpgid), so its pgid equals its pid and the negative
// pid reaches the whole group.
func killProcessGroup(pid int) error {
	return syscall.Kill(-pid, syscall.SIGKILL)
}

// commandMentions reports whether the process at pid runs a command that names
// the token — the session id, which appears in the core's config path. A reused
// pid runs some other command and does not match, so it is spared.
func commandMentions(pid int, token string) bool {
	out, err := exec.Command("ps", "-o", "command=", "-p", itoa(pid)).Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), token)
}

// itoa avoids importing strconv just for one small conversion.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
