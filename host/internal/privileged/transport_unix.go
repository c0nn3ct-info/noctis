//go:build unix

package privileged

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// readBeforeDenial: a socket's buffer takes the denial while the peer's
// request sits unread, so a refusal answers at once (refuse).
const readBeforeDenial = false

// The unix transport: a socket the installed service listens on, and the
// owner's dial to it. Both sides authenticate — the client checks who owns the
// endpoint (CheckEndpoint), the service checks who connected (peerUID) — because
// neither question answers the other. A trusted endpoint says the code behind
// it is the machine's; a trusted peer says the request is the console user's.

// StatEndpoint reads what CheckEndpoint needs about a path. A path with nothing
// at it is ErrNoBroker: not installed, which is a mode-3 refusal, not a fault.
func StatEndpoint(path string) (EndpointInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return EndpointInfo{}, fmt.Errorf("%w: nothing at %s", ErrNoBroker, path)
		}
		return EndpointInfo{}, err
	}
	// A directory that cannot be read leaves the owner at -1, which the check
	// refuses: an endpoint whose surroundings cannot be judged is not trusted.
	info := EndpointInfo{Socket: fi.Mode()&fs.ModeSocket != 0, OwnerUID: uidOf(fi), DirOwnerUID: -1}
	if di, err := os.Stat(filepath.Dir(path)); err == nil {
		info.DirOwnerUID, info.DirMode = uidOf(di), di.Mode()
	}
	return info, nil
}

// StatStateDir reads what CheckStateDir needs about a path. A directory that is
// not there is said plainly: the installer places it, so its absence means the
// service is not installed rather than that it is unsafe.
func StatStateDir(path string) (StateInfo, error) {
	fi, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return StateInfo{}, fmt.Errorf("the state directory %s does not exist; the service is not installed", path)
		}
		return StateInfo{}, err
	}
	return StateInfo{Dir: fi.IsDir(), OwnerUID: uidOf(fi), Mode: fi.Mode()}, nil
}

// uidOf reads a file's owning uid. A stat that carries no unix owner reads as
// -1, which CheckEndpoint refuses like any other non-root owner.
func uidOf(fi os.FileInfo) int {
	uid := -1
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		uid = int(st.Uid)
	}
	return uid
}

// statEndpoint is a seam. The ownership rule cannot be satisfied through a real
// filesystem without being root, so a test describes a root-owned endpoint over
// a socket it can actually create — the same seam runtimefs takes for the same
// reason.
var statEndpoint = StatEndpoint

// Dial checks the endpoint's ownership and, only if it holds up, connects. The
// check comes first on purpose: a socket that is not the installed service's is
// never spoken to, so nothing about the session reaches it.
func Dial(path string) (*Conn, error) {
	info, err := statEndpoint(path)
	if err != nil {
		return nil, err
	}
	if err := CheckEndpoint(info); err != nil {
		return nil, err
	}
	sock, err := net.Dial("unix", path)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNoBroker, err)
	}
	return &Conn{Client: NewClient(sock), sock: sock}, nil
}

// Listen opens the endpoint for the installed service. A stale socket left by a
// killed service is removed first; a live one makes the bind fail, which is the
// right answer — two brokers must not share a machine.
//
// The socket is left writable so the console user can connect; the directory is
// what carries the trust, and it is made 0755 here rather than left to the
// installer. systemd can make it with RuntimeDirectory=, but launchd has no
// equivalent, so a service started by one would find no directory to bind in.
// Made by a root service it is root's and unwritable by anyone else, which is
// exactly what a client's own check demands; made by a user running this by
// hand it is theirs, and every client refuses it, as it should.
func Listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSocket != 0 {
		_ = os.Remove(path)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

// peerOf reads who connected: on unix, the uid the kernel recorded for the
// socket's other end.
func peerOf(sock net.Conn) (Peer, error) {
	uid, err := peerUID(sock)
	if err != nil {
		return Peer{UID: -1}, err
	}
	return Peer{UID: uid}, nil
}
