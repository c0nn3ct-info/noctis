//go:build linux

package privileged

import (
	"errors"
	"net"

	"golang.org/x/sys/unix"
)

// peerUID reads the uid at the other end of a unix socket. Linux answers with a
// ucred over SO_PEERCRED, set by the kernel at connect time.
func peerUID(sock net.Conn) (int, error) {
	uc, ok := sock.(*net.UnixConn)
	if !ok {
		return -1, errors.New("a peer's credentials can only be read from a unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *unix.Ucred
	var inner error
	if err := raw.Control(func(fd uintptr) {
		cred, inner = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return -1, err
	}
	if inner != nil {
		return -1, inner
	}
	return int(cred.Uid), nil
}
