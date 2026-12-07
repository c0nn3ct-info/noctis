package service

import (
	"os"
	"path/filepath"
	"syscall"

	"noctis/internal/privileged"

	"golang.org/x/sys/windows"
)

// The descriptors the installer gives its directories. Both are protected, so
// nothing their parents hand down reaches them. Users may read and run the
// binaries, and nothing more; the state directory is SYSTEM's and
// Administrators' alone, as privileged.SecureStateDir makes it.
const (
	libexecSDDL = "O:BAD:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;GRGX;;;BU)"
	stateSDDL   = "O:BAD:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)"
)

// readSecurity reads the descriptor of the opened entry. A reparse point
// can never redirect this check to a different object's descriptor.
func readSecurity(path string) (winSecurity, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return winSecurity{}, err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return winSecurity{}, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return winSecurity{}, err
	}
	owner, aces, err := privileged.HandleSecurity(h)
	if err != nil {
		return winSecurity{}, err
	}
	s := winSecurity{Owner: owner, Reparse: info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0}
	for _, a := range aces {
		s.ACEs = append(s.ACEs, winACE{SID: a.SID, Mask: a.Mask, InheritOnly: a.InheritOnly})
	}
	return s, nil
}

// rootOnly fails unless a path the installer owns is trusted (judgeLeaf).
func rootOnly(path string) error {
	s, err := readSecurity(path)
	if err != nil {
		return err
	}
	return judgeLeaf(path, s)
}

// rootLink fails unless a reparse point on the way is trusted (judgeLink).
func rootLink(path string) error {
	s, err := readSecurity(path)
	if err != nil {
		return err
	}
	return judgeLink(path, s)
}

// rootAncestor fails unless an existing directory on the way to an installer
// path is trusted (judgeAncestor).
func rootAncestor(path string) error {
	s, err := readSecurity(path)
	if err != nil {
		return err
	}
	return judgeAncestor(path, s)
}

// isLink reports a reparse point. Go reports a junction as irregular rather
// than as a symlink, so the attribute is read instead of the mode.
func isLink(fi os.FileInfo) bool {
	d, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return ok && d.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// secureDir makes one of the installer's directories, or secures the one
// there, with its descriptor. The state directory takes the state descriptor,
// every other the binaries' one.
func secureDir(lay Layout, path string, _ os.FileMode) error {
	if err := privileged.SecureDir(path, installerDirSDDL(lay, path)); err != nil {
		return err
	}
	return rootOnly(path)
}

func installerDirSDDL(lay Layout, path string) string {
	if path == lay.State {
		return stateSDDL
	}
	return libexecSDDL
}

// createManagedDir creates the installer's directory with its descriptor
// from the start, and fails if the name is taken (review H5): what is there
// was not made by this install and is judged before it is kept. The parent is
// the system's own %ProgramFiles% or %ProgramData%, already judged as an
// ancestor by checkOwnership.
func createManagedDir(lay Layout, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return privileged.CreateSecureDir(path, installerDirSDDL(lay, path))
}

// coreSDDL is the capture core's own descriptor: SYSTEM and the
// administrators only, not inherited from Libexec, which lets the users read
// and run what is in it. The filter exempts the core by its image path, so a
// user who could run this file would get that exemption (review H2); the
// broker beside it keeps the users' read and execute.
const coreSDDL = "D:P(A;;GA;;;SY)(A;;GA;;;BA)"

func secureCore(path string) error { return privileged.SetProtectedDACL(path, coreSDDL) }

// trustState is the state directory's own check on top of rootOnly: the one
// the service runs at every start (privileged.CheckStateDir), so a directory
// the installer keeps is one the service will accept.
func trustState(path string) error {
	if err := rootOnly(path); err != nil {
		return err
	}
	info, err := privileged.StatStateDir(path)
	if err != nil {
		return err
	}
	return privileged.CheckStateDir(info)
}

// ownByAdmin names Administrators as the owner of what the installer made; see
// privileged.SetOwnerAdministrators for why it is named and not left to policy.
func ownByAdmin(path string) error { return privileged.SetOwnerAdministrators(path) }

// scheduleDelete asks Windows to delete path at the next restart, the one way
// to remove the file of a program that is still running. It needs an
// administrator, which the uninstaller is.
var scheduleDelete = func(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(p, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT); err != nil {
		return &os.PathError{Op: "schedule deletion", Path: path, Err: err}
	}
	return nil
}
