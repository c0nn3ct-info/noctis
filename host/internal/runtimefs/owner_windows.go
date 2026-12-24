//go:build windows

package runtimefs

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ownedByCurrentUser accepts a directory the token's user owns, and one owned
// by Administrators when that user is an administrator: an elevated process
// of an administrator creates what it creates owned by Administrators. The
// UAC-filtered token of the same user has Administrators only as a deny-only
// group, so its linked (elevated) token is asked too; that heals directories
// an elevated run of an earlier build left behind. Anything else is refused.
func ownedByCurrentUser(path string, _ os.FileInfo) bool {
	owner, err := pathOwner(path)
	if err != nil {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	if owner.Equals(user.User.Sid) {
		return true
	}
	if !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return false
	}
	return tokenIsAdmin() || linkedTokenIsAdmin()
}

// Seams: the owner check's answers, which a test cannot get from a real
// token without a second account.
var (
	pathOwner          = securityOwner
	tokenIsAdmin       = func() bool { return adminMember(0) }
	linkedTokenIsAdmin = linkedAdmin
)

func securityOwner(path string) (*windows.SID, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, err
	}
	if owner == nil {
		return nil, errors.New("no owner")
	}
	return owner, nil
}

// adminMember asks whether token (zero: this process's) has Administrators
// enabled, which a deny-only entry is not.
func adminMember(token windows.Token) bool {
	ba, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false
	}
	member, err := token.IsMember(ba)
	return err == nil && member
}

// linkedAdmin asks the elevated token linked to a UAC-filtered one. A
// standard user has no linked token.
func linkedAdmin() bool {
	linked, err := windows.GetCurrentProcessToken().GetLinkedToken()
	if err != nil {
		return false
	}
	defer linked.Close()
	return adminMember(linked)
}

// makeDirs creates dir and its missing parents, as os.MkdirAll does, but
// each missing level is created here with CreateDirectory and a descriptor
// that names only the owner: the token's user. Run elevated, an
// administrator's process would otherwise create them owned by
// Administrators, and the same user's unelevated commands would then depend
// on the linked-token answer above (review B1). The descriptor carries no
// DACL, so each directory inherits its folder's rights as before. A level
// that exists, or appears before the create (ERROR_ALREADY_EXISTS), is never
// modified, and no owner is changed after creation: ownership comes only
// with the creation of the directory object itself (review F6 2).
func makeDirs(dir string) error {
	dir = filepath.Clean(dir)
	// The levels that do not exist, deepest first; an existing one ends the
	// walk and must be a directory.
	var missing []string
	for d := dir; ; {
		fi, err := os.Stat(d)
		if err == nil {
			if !fi.IsDir() {
				return &os.PathError{Op: "mkdir", Path: d, Err: errNotDir}
			}
			break
		}
		if !os.IsNotExist(err) {
			return err
		}
		missing = append(missing, d)
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	if len(missing) == 0 {
		return nil
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("reading the token's user: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + user.User.Sid.String())
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	for i := len(missing) - 1; i >= 0; i-- {
		d := missing[i]
		err := createDirectory(d, sa)
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			// A target that refuses a descriptor (one with no ACLs at all)
			// has no owner to set: create it as is.
			err = createDirectory(d, nil)
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
			// Not ours: left exactly as it is, and only used if it is a
			// directory. The final checks judge the leaf.
			if fi, serr := os.Stat(d); serr != nil || !fi.IsDir() {
				return &os.PathError{Op: "mkdir", Path: d, Err: errNotDir}
			}
			continue
		}
		if err != nil {
			return &os.PathError{Op: "mkdir", Path: d, Err: err}
		}
	}
	return nil
}

// errNotDir is a level in the way that is not a directory. syscall.ENOTDIR
// is ERROR_PATH_NOT_FOUND on Windows, whose text says nothing of the kind.
var errNotDir = errors.New("not a directory")

// createDirectory is CreateDirectory; a seam, so a test can be a level that
// appears in the race or a target that refuses descriptors.
var createDirectory = func(path string, sa *windows.SecurityAttributes) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.CreateDirectory(p, sa)
}

// ReplaceFile waits for the same-volume rename to reach disk on Windows. A
// target somebody has open for a moment is waited for; see whileHeld.
func ReplaceFile(from, to string) error {
	src, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return whileHeld(func() error {
		if err := windows.MoveFileEx(src, dst, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
		}
		return nil
	})
}

// RemoveFile is os.Remove that waits for a file somebody has open for a
// moment; see whileHeld.
func RemoveFile(path string) error {
	return whileHeld(func() error { return os.Remove(path) })
}

// RemoveTree is os.RemoveAll with the same patience.
func RemoveTree(path string) error {
	return whileHeld(func() error { return os.RemoveAll(path) })
}

// heldFor bounds the wait for a file another program holds, heldPoll is how
// often it is tried again. Vars so a test can lower them.
var (
	heldFor  = time.Second
	heldPoll = 5 * time.Millisecond
)

// whileHeld runs a replace or a removal again while it fails because somebody
// has the file open. Windows refuses both unless every open handle allows
// deletion: openShared's do, those of an antivirus, an indexer or an older
// noctis need not. Such a handle lives for milliseconds. A refusal that lasts
// is returned as it is: ERROR_ACCESS_DENIED is also what a file one has no
// right to says.
func whileHeld(op func() error) error {
	for until := time.Now().Add(heldFor); ; time.Sleep(heldPoll) {
		err := op()
		if err == nil || !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) || time.Now().After(until) {
			return err
		}
	}
}

// openShared opens a file for reading without standing in the way of the
// process that owns it. os.Open does not allow deletion on Windows, so for as
// long as a reader holds the file its owner could neither replace nor remove
// it.
func openShared(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// createTempFile creates a temp file as os.CreateTemp does. A private one (a
// mode with no group or other bits) is created already carrying the Windows
// form of that mode: a protected DACL that lets the current user, SYSTEM and
// the administrators in, and nobody else. A mode is no guard on Windows, and
// a file inherits its directory's rights: a backup holding credentials,
// exported to a folder Users may read, would be readable by every account on
// the machine. Set at creation, there is no moment in which another account
// can open the file under the inherited rights and keep the handle.
// MoveFileEx keeps the descriptor through the replace.
func createTempFile(dir, pattern string, private bool) (tempFile, error) {
	if !private {
		return os.CreateTemp(dir, pattern)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FA;;;SY)(A;;FA;;;BA)")
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	prefix, suffix := pattern, ""
	if i := strings.LastIndex(pattern, "*"); i >= 0 {
		prefix, suffix = pattern[:i], pattern[i+1:]
	}
	for range 10000 {
		name := filepath.Join(dir, prefix+strconv.FormatUint(uint64(rand.Uint32()), 10)+suffix)
		h, err := createNew(name, sa)
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			// A target that refuses a descriptor (one with no ACLs at all)
			// has nothing to protect the file with: create it as is.
			h, err = createNew(name, nil)
		}
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			continue
		}
		if err != nil {
			return nil, &os.PathError{Op: "createtemp", Path: name, Err: err}
		}
		return os.NewFile(uintptr(h), name), nil
	}
	return nil, &os.PathError{Op: "createtemp", Path: filepath.Join(dir, pattern), Err: os.ErrExist}
}

// createNew is CreateFile with CREATE_NEW and the sharing os.Create uses; a
// seam, so a test can be a target that refuses descriptors.
var createNew = func(name string, sa *windows.SecurityAttributes) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
}
