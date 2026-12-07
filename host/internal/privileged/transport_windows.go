//go:build windows

package privileged

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// The Windows transport: a named pipe the installed service listens on, and the
// owner's dial to it. Both sides authenticate, as on unix, because neither
// question answers the other: the client checks that the pipe it reached is
// owned by LocalSystem (serverTrusted), the service checks who connected, from
// the token the client presented at identification level (peerOf).

// pipeDACL is the pipe's access list. SYSTEM and Administrators hold it fully;
// any authenticated local user may connect, as any local user may connect to
// the unix socket, and the service then authorizes each peer by its token.
//
// Users get pipeUserAccess, not GRGW: on a pipe GENERIC_WRITE maps to
// FILE_GENERIC_WRITE, whose FILE_APPEND_DATA bit is FILE_CREATE_PIPE_INSTANCE,
// and a user holding it could add instances of the service's pipe and answer
// the service's clients. Without it only SYSTEM and Administrators can create
// an instance under this name while the pipe exists.
//
// go-winio creates the pipe rejecting remote clients, and its first instance
// with FILE_CREATE, so a name some process already holds makes Listen fail
// rather than share the name.
const pipeDACL = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x0012019b;;;AU)"

// pipeUserAccess is what pipeDACL gives authenticated users, and what a client
// asks for when it dials: FILE_GENERIC_READ|FILE_GENERIC_WRITE without
// FILE_APPEND_DATA (FILE_CREATE_PIPE_INSTANCE). It keeps READ_CONTROL, which
// the client needs to read the pipe's owner, and SYNCHRONIZE. The dial cannot
// ask for GENERIC_WRITE, as go-winio's DialPipe does: that maps to a mask with
// FILE_APPEND_DATA, which a user is no longer granted, so the open would fail.
const pipeUserAccess = 0x0012019b

// readBeforeDenial: a named pipe has no write buffer, so a refusal reads the
// peer's request before it answers (refuse).
const readBeforeDenial = true

// pipeOwner names the pipe's owner, LocalSystem, rather than leaving it to the
// token's default owner, which for LocalSystem may be Administrators. The
// owner is what a client trusts (checkPipeOwner).
const pipeOwner = "O:SY"

// pipeSecurity is the descriptor Listen creates the pipe with. Only a process
// running as LocalSystem may name LocalSystem the owner; any other creator (a
// test, or a broker an administrator runs by hand) gets the descriptor without
// an owner, so it becomes the owner itself, and a client refuses its pipe. It
// is a seam because a test process that is not an administrator cannot add the
// instances its own pipe serves on under pipeDACL; the real descriptor has its
// own tests.
var pipeSecurity = defaultPipeSecurity

func defaultPipeSecurity() (string, error) {
	sid, err := tokenSID(windows.GetCurrentProcessToken())
	if err != nil {
		return "", fmt.Errorf("reading the user the pipe is created as: %w", err)
	}
	if sid == systemSID {
		return pipeOwner + pipeDACL, nil
	}
	return pipeDACL, nil
}

// dialTimeout bounds how long a dial waits for a free instance of the pipe.
const dialTimeout = 5 * time.Second

// StatEndpoint says whether a pipe exists at path. A pipe has nothing a client
// could judge before connecting, so this is existence only: the trust is
// proved in Dial, from the pipe's owner. Nothing there is
// ErrNoBroker, as on unix.
//
// It asks WaitNamedPipe, which looks the name up without connecting. Opening
// the pipe to see whether it is there would take one of the service's
// instances and present it with a client that says nothing.
func StatEndpoint(path string) (EndpointInfo, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return EndpointInfo{}, err
	}
	// 1 is NMPWAIT_NOWAIT: an answer now, not a wait for a free instance.
	if r, _, e := procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(name)), 1); r == 0 {
		switch {
		case errors.Is(e, windows.ERROR_FILE_NOT_FOUND):
			return EndpointInfo{}, fmt.Errorf("%w: nothing at %s", ErrNoBroker, path)
		case errors.Is(e, windows.ERROR_SEM_TIMEOUT):
			// Every instance is busy: the pipe is there.
		default:
			return EndpointInfo{}, fmt.Errorf("looking up %s: %w", path, e)
		}
	}
	return EndpointInfo{Pipe: true, OwnerUID: -1, DirOwnerUID: -1}, nil
}

var procWaitNamedPipeW = windows.NewLazySystemDLL("kernel32.dll").NewProc("WaitNamedPipeW")

// Dial connects to the pipe and, before a byte is sent, checks that the pipe
// it reached is owned by LocalSystem. The check is after the connect, not
// before as on unix, because it reads the owner from the connected handle:
// the object this client was given, not whatever the name resolves to on a
// second lookup. Anything that fails it is closed unspoken to.
func Dial(path string) (*Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	// Identification level: the service may read who this is from the
	// connection itself (peerOf), and may not act as this user.
	sock, err := winio.DialPipeAccessImpLevel(ctx, path, pipeUserAccess, winio.PipeImpLevelIdentification)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNoBroker, err)
	}
	h, err := pipeHandle(sock)
	if err != nil {
		err = fmt.Errorf("%w: %v", ErrUntrusted, err)
	} else {
		err = serverTrusted(h)
	}
	if err != nil {
		_ = sock.Close()
		return nil, err
	}
	return &Conn{Client: NewClient(sock), sock: sock}, nil
}

// Listen opens the pipe for the installed service, with pipeSecurity as its
// security descriptor.
func Listen(path string) (net.Listener, error) {
	sddl, err := pipeSecurity()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: sddl})
}

// StatStateDir reads what CheckStateDir needs about the state directory: its
// owner SID and every allowing entry of its DACL. A directory that is not there
// is said plainly, as on unix: its absence means the service is not installed.
func StatStateDir(path string) (StateInfo, error) {
	fi, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return StateInfo{}, fmt.Errorf("the state directory %s does not exist; the service is not installed", path)
		}
		return StateInfo{}, err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return StateInfo{}, fmt.Errorf("reading the security of %s: %w", path, err)
	}
	info := StateInfo{Dir: fi.IsDir(), OwnerUID: -1, ACL: true}
	// An owner that cannot be read stays "", which the check refuses.
	if owner, _, err := sd.Owner(); err == nil && owner != nil {
		info.OwnerSID = owner.String()
	}
	allowed, err := daclAllows(sd)
	if err != nil {
		return StateInfo{}, fmt.Errorf("reading the DACL of %s: %w", path, err)
	}
	info.Allowed = allowed
	return info, nil
}

// HandleSecurity reads the owner SID and every allowing DACL entry of an open
// file or directory, the way StatStateDir reads the state directory's. Reading
// through the handle judges the very object that was opened, not whatever a
// path names a moment later. An owner that cannot be read is "".
func HandleSecurity(h windows.Handle) (owner string, allowed []DACLEntry, err error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", nil, err
	}
	if o, _, err := sd.Owner(); err == nil && o != nil {
		owner = o.String()
	}
	allowed, err = daclAllows(sd)
	if err != nil {
		return "", nil, err
	}
	return owner, allowed, nil
}

// everyRight is the mask recorded for an entry whose rights are not read, so
// it is refused like one that grants everything.
const everyRight = ^uint32(0)

// daclAllows lists the allowing entries of a security descriptor's DACL, in
// the form the state directory's check reads.
func daclAllows(sd *windows.SECURITY_DESCRIPTOR) ([]DACLEntry, error) {
	aces, err := daclWalk(sd)
	if err != nil {
		return nil, err
	}
	out := make([]DACLEntry, len(aces))
	for i, a := range aces {
		out[i] = DACLEntry{SID: a.SID, Mask: a.Mask, InheritOnly: a.InheritOnly}
	}
	return out, nil
}

// ACE is one access-allowing entry of a DACL as ReadSecurity reports it: who,
// the access mask, and whether it is inherit-only (it grants nothing on the
// object itself, only on what is created inside).
type ACE struct {
	SID         string
	Mask        uint32
	InheritOnly bool
}

// ReadSecurity reads a path's owner SID and every allowing entry of its DACL,
// for a caller with trust rules of its own (the installer judges its
// directories and files by them). It reads the object the path names: a
// caller that must not follow a reparse point checks for one first. An owner
// that cannot be read is "", which no rule trusts.
func ReadSecurity(path string) (owner string, aces []ACE, err error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", nil, fmt.Errorf("reading the security of %s: %w", path, err)
	}
	if o, _, err := sd.Owner(); err == nil && o != nil {
		owner = o.String()
	}
	aces, err = daclWalk(sd)
	if err != nil {
		return "", nil, fmt.Errorf("reading the DACL of %s: %w", path, err)
	}
	return owner, aces, nil
}

// daclWalk lists the allowing entries of a security descriptor's DACL.
// Denying entries are left out: they only take rights away, so ignoring them
// can only make a check stricter. A missing or NULL DACL grants everyone
// everything and is recorded as that; an allowing entry of a type whose SID
// this does not parse (object and callback entries) is recorded with no SID
// and every right, so it is refused rather than skipped.
func daclWalk(sd *windows.SECURITY_DESCRIPTOR) ([]ACE, error) {
	const everyone = "S-1-1-0"
	dacl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || (err == nil && dacl == nil) {
		return []ACE{{SID: everyone, Mask: everyRight}}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []ACE
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return nil, err
		}
		io := ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			out = append(out, ACE{SID: sid.String(), Mask: uint32(ace.Mask), InheritOnly: io})
		case accessDeniedACE, accessDeniedObjectACE, accessDeniedCallbackACE, accessDeniedCallbackObjectACE:
		default:
			out = append(out, ACE{Mask: everyRight, InheritOnly: io})
		}
	}
	return out, nil
}

// The denying ACE types (winnt.h); x/sys names only the plain one.
const (
	accessDeniedACE               = windows.ACCESS_DENIED_ACE_TYPE // 1
	accessDeniedObjectACE         = 6
	accessDeniedCallbackACE       = 10
	accessDeniedCallbackObjectACE = 12
)

// stateSDDL is the state directory's security descriptor: owned by
// Administrators, and SYSTEM and Administrators alone may do anything in it or
// in anything created inside. The DACL is protected, so nothing ProgramData
// hands down — it lets Users create files in its subdirectories — reaches it.
const stateSDDL = "O:BAD:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)"

// SecureStateDir makes the state directory the installer places, or secures
// one that is already there: owner Administrators, the protected DACL above.
//
// It secures the directory, not what may already be inside one that existed:
// an installer that finds a directory it did not make has to judge its
// contents itself.
func SecureStateDir(path string) error { return SecureDir(path, stateSDDL) }

// SecureDir makes a directory with the security descriptor sddl (an owner and
// a DACL), or gives an existing one that owner and DACL, protected so nothing
// is inherited from its parent. A new directory is created with the
// descriptor rather than secured after, so it never exists for a moment under
// its parent's inherited rights (ProgramData's let Users create files in its
// subdirectories).
func SecureDir(path, sddl string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := CreateSecureDir(path, sddl); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	return setSecurity(path, sddl, true)
}

// CreateSecureDir creates only the final path component with its protected
// descriptor. A caller must judge an existing object before securing it.
func CreateSecureDir(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	if err := windows.CreateDirectory(name, sa); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

// SetProtectedDACL applies the supplied file DACL without changing its owner.
func SetProtectedDACL(path, sddl string) error { return setSecurity(path, sddl, false) }

func setSecurity(path, sddl string, setOwner bool) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	var owner *windows.SID
	if setOwner {
		owner, _, err = sd.Owner()
		if err != nil {
			return err
		}
		flags |= windows.OWNER_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, flags, owner, nil, dacl, nil); err != nil {
		return fmt.Errorf("securing %s: %w", path, err)
	}
	return nil
}

// SetOwnerAdministrators makes BUILTIN\Administrators the owner of a file or
// directory, leaving its DACL alone. What an elevated process creates may be
// owned by the user who elevated it, depending on a local policy; the
// installer's trust rules accept only SYSTEM, Administrators and
// TrustedInstaller, so it names the owner rather than depend on that policy.
func SetOwnerAdministrators(path string) error {
	sid, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION,
		sid, nil, nil, nil); err != nil {
		return fmt.Errorf("setting the owner of %s: %w", path, err)
	}
	return nil
}
