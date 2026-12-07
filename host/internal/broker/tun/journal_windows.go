package tun

import (
	"fmt"
	"io"
	"os"

	"noctis/internal/privileged"
	"noctis/internal/runtimefs"

	"golang.org/x/sys/windows"
)

// trustedJournalOwner: the journal is the service's (LocalSystem) or an
// administrator's, as every file of the state directory must be.
func trustedJournalOwner(owner string) bool {
	return owner == privileged.SystemSID || owner == privileged.AdminsSID || owner == privileged.TrustedInstallerSID
}

// prepareJournalFile makes a temp record one the next broker will trust.
func prepareJournalFile(f *os.File) error { return prepareJournalFileFor(f, trustedJournalOwner) }

// prepareJournalFileFor is prepareJournalFile with the judge of a trusted SID
// given: the product passes trustedJournalOwner, and only the tests, whose
// state directories are their own user's, pass anything else.
func prepareJournalFileFor(f *os.File, trusted func(sid string) bool) error {
	owner, _, err := privileged.HandleSecurity(windows.Handle(f.Fd()))
	if err != nil || trusted(owner) {
		return err
	}
	// Elevated recovery can create files owned by the calling user, depending
	// on local policy. The next broker must be able to trust them after a crash.
	return privileged.SetOwnerAdministrators(f.Name())
}

// readJournal reads the record through one handle whose type, owner and
// descriptor are judged first (review H5): a record that someone other than
// SYSTEM or the administrators could have written is refused before the
// privileged recovery acts on it. The refusal is not ErrCorrupt, so the
// recovery keeps the filter and starts nothing rather than flushing it.
func readJournal(path string) ([]byte, error) { return readJournalFor(path, trustedJournalOwner) }

// readJournalFor is readJournal with the judge of a trusted SID given, as
// prepareJournalFileFor.
func readJournalFor(path string, trusted func(sid string) bool) ([]byte, error) {
	// Open the leaf itself and keep writers and renames out until the read has
	// finished. Security and contents must come from the same object.
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	info, err := infoOfHandle(h)
	if err != nil {
		return nil, err
	}
	if !info.Regular || !trusted(info.OwnerSID) {
		return nil, fmt.Errorf("%s: %w: type or owner", path, ErrUntrusted)
	}
	for _, e := range info.ACL {
		if e.Mask&privileged.WriteRights != 0 && !trusted(e.SID) {
			return nil, fmt.Errorf("%s: %w: write access for %q", path, ErrUntrusted, e.SID)
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if int64(len(data)) > maxSize {
		return nil, fmt.Errorf("%s: %w (%d bytes)", path, runtimefs.ErrTooLarge, maxSize)
	}
	return data, err
}
