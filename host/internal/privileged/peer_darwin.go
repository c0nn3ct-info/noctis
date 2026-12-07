//go:build darwin

package privileged

import (
	"errors"
	"net"

	"golang.org/x/sys/unix"
)

// peerUID reads the uid at the other end of a unix socket. Darwin answers with
// an xucred over LOCAL_PEERCRED, which the kernel fills at connect time — the
// peer cannot state its own identity, so this is an authentication and not a
// claim to be checked.
func peerUID(sock net.Conn) (int, error) {
	uc, ok := sock.(*net.UnixConn)
	if !ok {
		return -1, errors.New("a peer's credentials can only be read from a unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *unix.Xucred
	var inner error
	if err := raw.Control(func(fd uintptr) {
		cred, inner = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); err != nil {
		return -1, err
	}
	if inner != nil {
		return -1, inner
	}
	return int(cred.Uid), nil
}
