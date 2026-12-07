package privileged

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
)

// Where an owner finds the broker, and what makes finding it mean anything.
//
// The trust model (§4.5) turns on one rule: there is no user-run broker. A
// process that speaks this protocol is only the privileged component if the
// machine's own installer put it there, and the client is the side that has to
// insist on it — otherwise any user could listen on the endpoint and be handed
// the intent of a session that believes it is talking to a root-owned service.
// So the client checks the endpoint's ownership before it sends a byte, and a
// planted socket reads as no broker at all rather than as one to trust.

// Errors a client tells apart when it looks for a broker. Neither is a failure
// of the session: both mean mode 3 cannot run and mode 0 or 2 can.
var (
	// ErrNoBroker: nothing is listening. The privileged component is not
	// installed, or is not running.
	ErrNoBroker = errors.New("no privileged component is listening")
	// ErrUntrusted: something is listening, but not as the installed service.
	// It is refused, not dialled.
	ErrUntrusted = errors.New("the endpoint is not the installed privileged component")
	// ErrUnsafeState: the directory the service journals into is not root's
	// alone, so its journal could be forged. The service refuses to start on
	// one; this is the machine side's counterpart to ErrUntrusted.
	ErrUnsafeState = errors.New("the state directory is not safe for a privileged journal")
)

// systemRoot is "" outside tests. A test binary moves it under a directory of
// its own with SetSystemRootForTests, so a developer's machine with the
// service installed does not answer the tests that expect none.
var systemRoot string

// SetSystemRootForTests prefixes the system paths below with root. Only a
// test's TestMain calls it, before any test runs.
func SetSystemRootForTests(root string) { systemRoot = root }

// SystemRoot is the prefix the system paths carry: "" outside tests.
func SystemRoot() string { return systemRoot }

// DefaultEndpoint is where this OS's installed service listens. The paths are
// the system's own, not the user's: a per-user path would be writable by the
// user and could never carry the trust the check below demands. An OS with no
// broker form yet answers "".
func DefaultEndpoint(goos string) string {
	switch goos {
	case "darwin":
		return systemRoot + "/var/run/noctis/broker.sock"
	case "linux":
		return systemRoot + "/run/noctis/broker.sock"
	case "windows":
		// A pipe name has no directory to move: a test root gets a name of
		// its own instead, so a machine with the service installed does not
		// answer the tests either.
		if systemRoot != "" {
			return `\\.\pipe\noctis-broker-` + filepath.Base(systemRoot)
		}
		return `\\.\pipe\noctis-broker`
	}
	return ""
}

// EndpointInfo is what a trust decision needs to know about an endpoint. It is
// a value, not a path, because the ownership rules are not testable through a
// real filesystem without being root — the same reason runtimefs takes its
// owner check as a seam.
type EndpointInfo struct {
	// Socket is whether the path is a socket at all.
	Socket bool
	// Pipe is set only by the Windows stat: a named pipe exists at the path.
	// Its owner is read from a connected handle, so its trust is proved at
	// the dial, on the very pipe the client reached, rather than here by a
	// lookup of the name that a later open need not agree with.
	Pipe bool
	// OwnerUID owns the socket; DirOwnerUID and DirMode describe the directory
	// holding it. An owner that cannot be read is -1, which is never trusted.
	OwnerUID    int
	DirOwnerUID int
	DirMode     fs.FileMode
}

// CheckEndpoint accepts only an endpoint an unprivileged user could not have
// planted: the socket and the directory holding it are both root's, and the
// directory is not writable by anyone else — otherwise a user could unlink the
// real socket and bind their own in its place.
//
// The socket's own mode is deliberately not checked. Connecting to a unix
// socket needs write permission on it, so the service has to leave it writable
// for the console user; what makes it trustworthy is who owns it and who can
// replace it, not who can talk to it.
//
// A named pipe passes here on existing alone; Dial refuses it unless the pipe
// it reached is owned by LocalSystem. Only the Windows
// stat ever reports a pipe, so the unix rules below judge every socket.
func CheckEndpoint(info EndpointInfo) error {
	if info.Pipe {
		return nil
	}
	if !info.Socket {
		return fmt.Errorf("%w: it is not a socket", ErrUntrusted)
	}
	if info.OwnerUID != 0 {
		return fmt.Errorf("%w: the socket is owned by uid %d, not root", ErrUntrusted, info.OwnerUID)
	}
	if info.DirOwnerUID != 0 {
		return fmt.Errorf("%w: the directory holding the socket is owned by uid %d, not root", ErrUntrusted, info.DirOwnerUID)
	}
	if perm := info.DirMode.Perm(); perm&0o022 != 0 {
		return fmt.Errorf("%w: the directory holding the socket is writable by others (%#o), so the socket could be replaced", ErrUntrusted, perm)
	}
	return nil
}

// NetworkdDropIn is the systemd-networkd configuration drop-in the linux
// install writes so networkd keeps the capture's routing rules (see
// service.EnsureNetworkd).
const NetworkdDropIn = "/etc/systemd/networkd.conf.d/noctis.conf"

// SystemStateDir is where the installed service keeps its journal on this OS.
// It is the system's own state, not the user's: the journal records what the
// service changed in the machine, and it has to survive a reboot for a recovery
// to have anything to read.
//
// darwin mirrors the user's own root one level up rather than using /var/db,
// which is the system's; linux takes the path systemd's StateDirectory= makes;
// windows takes ProgramData. getenv is passed in so all three are answerable
// from any host.
func SystemStateDir(goos string, getenv func(string) string) string {
	switch goos {
	case "darwin":
		return systemRoot + "/Library/Application Support/Noctis"
	case "linux":
		return systemRoot + "/var/lib/noctis"
	case "windows":
		base := getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return base + `\Noctis`
	}
	return ""
}

// StateInfo is what a trust decision needs about the service's state directory.
// Unix fills OwnerUID and Mode; Windows sets ACL and fills OwnerSID and Allowed,
// because ownership there is a security descriptor and not a uid and a mode.
type StateInfo struct {
	Dir      bool
	OwnerUID int
	Mode     fs.FileMode
	// ACL is set only by the Windows stat, and selects the rules that read
	// OwnerSID and Allowed instead of OwnerUID and Mode.
	ACL bool
	// OwnerSID owns the directory; "" when it cannot be read, which is refused.
	OwnerSID string
	// Allowed is every access-allowing entry of the directory's DACL, inherit-only
	// ones included: those reach the journal files written inside. An entry the
	// stat could not read is recorded with an empty SID and every right, and a
	// NULL DACL, which lets anyone do anything, as Everyone with every right —
	// both so the check refuses them rather than overlooking them.
	Allowed []DACLEntry
}

// DACLEntry is one access-allowing entry of a Windows DACL: who, and the access
// mask granted. InheritOnly marks an entry that only hands its rights down to
// what is created inside and grants nothing on the object itself; the state
// directory's check counts such entries all the same (they reach the journal).
type DACLEntry struct {
	SID         string
	Mask        uint32
	InheritOnly bool
}

// stateWriteRights are the rights on a directory that let a holder forge or
// remove what is in it, or take the directory over: add a file or a
// subdirectory, write data, extended attributes or attributes, delete it or a
// child, rewrite its DACL or owner, and the generic and maximum forms that
// include any of those. Attribute and EA writes are counted too: a state
// directory has no reason to hand them out, and refusing is the safe default.
const stateWriteRights = 0x2 | 0x4 | 0x10 | 0x40 | 0x100 | // ADD_FILE, ADD_SUBDIRECTORY, WRITE_EA, DELETE_CHILD, WRITE_ATTRIBUTES
	0x10000 | 0x40000 | 0x80000 | // DELETE, WRITE_DAC, WRITE_OWNER
	0x01000000 | 0x02000000 | 0x10000000 | 0x40000000 // ACCESS_SYSTEM_SECURITY, MAXIMUM_ALLOWED, GENERIC_ALL, GENERIC_WRITE

// stateWriters are the SIDs that may hold write rights on the state directory:
// the machine itself and its administrators, who already hold the machine.
// CREATOR OWNER only ever stands for whoever creates a child, and in this
// directory that can only be one of the others.
var stateWriters = map[string]bool{
	systemSID: true, adminsSID: true, trustedInstallerSID: true, creatorOwnerSID: true,
}

// CheckStateDir refuses a state directory anyone but root could write into.
//
// This is not tidiness. The journal holds the machine settings the service is
// to put back — servers, ports, bypass lists — and a recovery writes them into
// the OS. Anyone who can write the journal can therefore choose what a
// root-owned service writes into the machine's proxy configuration. The
// directory is a privilege boundary, and it is checked at startup rather than
// trusted because the installer meant well.
//
// On Windows the same rule reads as a security descriptor: owned by SYSTEM or
// Administrators, and no right to write into it held by anyone else.
func CheckStateDir(info StateInfo) error {
	if !info.Dir {
		return fmt.Errorf("%w: it is not a directory", ErrUnsafeState)
	}
	if info.ACL {
		return checkStateACL(info)
	}
	if info.OwnerUID != 0 {
		return fmt.Errorf("%w: it is owned by uid %d, not root", ErrUnsafeState, info.OwnerUID)
	}
	if perm := info.Mode.Perm(); perm&0o022 != 0 {
		return fmt.Errorf("%w: it is writable by others (%#o), so its journal could be forged", ErrUnsafeState, perm)
	}
	return nil
}

// checkStateACL is CheckStateDir's Windows form.
func checkStateACL(info StateInfo) error {
	if info.OwnerSID != systemSID && info.OwnerSID != adminsSID {
		return fmt.Errorf("%w: it is owned by %q, not SYSTEM or Administrators", ErrUnsafeState, info.OwnerSID)
	}
	for _, e := range info.Allowed {
		if e.Mask&stateWriteRights != 0 && !stateWriters[e.SID] {
			return fmt.Errorf("%w: its DACL lets %q write into it (access mask %#x), so its journal could be forged", ErrUnsafeState, e.SID, e.Mask)
		}
	}
	return nil
}
