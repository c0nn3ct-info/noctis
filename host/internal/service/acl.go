package service

import "fmt"

// The Windows form of "root's alone". A path there is trusted by its security
// descriptor: who owns it, and which rights its DACL hands to whom. The rules
// are kept apart from reading the descriptor so they are testable on any host
// over synthetic entries; owner_windows.go reads a real one and asks them.

// Well-known SIDs the rules name, in the string form a descriptor reduces to.
const (
	sidSystem           = "S-1-5-18"
	sidAdministrators   = "S-1-5-32-544"
	sidCreatorOwner     = "S-1-3-0"
	sidTrustedInstaller = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
)

// winACE is one access-allowing DACL entry. Denying entries never reach the
// rules: they only take rights away.
type winACE struct {
	SID         string
	Mask        uint32
	InheritOnly bool // grants nothing on the object itself, only on what is created inside
}

// winSecurity is a path's descriptor as the rules read it.
type winSecurity struct {
	Reparse bool // the path is a reparse point: a symlink, a junction, or another redirection
	Owner   string
	ACEs    []winACE
}

// Access rights (winnt.h) the rules weigh.
const (
	rightWriteData   = 0x2 // FILE_WRITE_DATA, FILE_ADD_FILE on a directory
	rightAppendData  = 0x4 // FILE_APPEND_DATA, FILE_ADD_SUBDIRECTORY on a directory
	rightWriteEA     = 0x10
	rightDeleteChild = 0x40
	rightWriteAttrs  = 0x100
	rightDelete      = 0x10000
	rightWriteDAC    = 0x40000
	rightWriteOwner  = 0x80000
	rightSystemSec   = 0x01000000 // ACCESS_SYSTEM_SECURITY
	rightMaxAllowed  = 0x02000000
	rightGenericAll  = 0x10000000
	rightGenericW    = 0x40000000
)

// leafWriteRights are what lets a holder change one of the installer's own
// paths: write into it (a file's data, a directory's entries, a planted DLL
// beside the binaries), change its attributes, delete or rename it, or take it
// over through its DACL or owner. They are the state directory's rights in
// privileged.CheckStateDir.
const leafWriteRights = rightWriteData | rightAppendData | rightWriteEA | rightDeleteChild | rightWriteAttrs |
	rightDelete | rightWriteDAC | rightWriteOwner | rightSystemSec | rightMaxAllowed | rightGenericAll | rightGenericW

// ancestorRights are what lets a holder of a directory on the way to an
// installer path move that path or put another in its place: delete or
// rename the directory, delete or rename what is in it, or take the directory
// over. Adding an entry is not among them, unlike for a leaf: Windows needs
// DELETE on a child or DELETE_CHILD on its parent to rename the child, so
// creating new names beside an existing one cannot displace it. The stock
// ancestors depend on that: C:\ lets Authenticated Users add a directory and
// C:\ProgramData lets Users add files, folders and attributes.
const ancestorRights = rightDeleteChild | rightDelete | rightWriteDAC | rightWriteOwner | rightSystemSec |
	rightMaxAllowed | rightGenericAll

// linkRights are what lets a holder of a reparse point on the way change where
// it leads: rewriting the reparse data needs write access to the link itself.
const linkRights = ancestorRights | rightWriteData | rightAppendData | rightWriteAttrs | rightGenericW

// trustedOwners may own an installer path or one on the way to it: the
// machine, its administrators and the OS's own installer, who hold the
// machine already.
var trustedOwners = map[string]bool{sidSystem: true, sidAdministrators: true, sidTrustedInstaller: true}

// trustedWriters may hold any right. CREATOR OWNER only ever stands for whoever
// creates a child, and creating one already needs a right these rules gate.
var trustedWriters = map[string]bool{sidSystem: true, sidAdministrators: true, sidTrustedInstaller: true, sidCreatorOwner: true}

// judgeLeaf is rootOnly's Windows rule for a path the installer owns (its
// directories, the binaries, the receipt): not a reparse point, owned by a
// trusted owner, and no right to change it held by anyone else. Inherit-only
// entries count: they reach what the service writes inside later.
func judgeLeaf(path string, s winSecurity) error {
	if s.Reparse {
		return fmt.Errorf("%s is a reparse point (a link or a junction); refusing to install under it", path)
	}
	return judge(path, s, leafWriteRights, true)
}

// judgeAncestor is the rule for an existing directory on the way to an
// installer path. Inherit-only entries are left out: they grant nothing on the
// directory itself, and the installer's own paths carry protected DACLs, so
// nothing is inherited from it either.
func judgeAncestor(path string, s winSecurity) error {
	if s.Reparse {
		return fmt.Errorf("%s is a reparse point; checked as a link", path)
	}
	return judge(path, s, ancestorRights, false)
}

// judgeLink is rootLink's rule for a reparse point on the way: trusted owner,
// and nobody else able to rewrite or replace it.
func judgeLink(path string, s winSecurity) error {
	return judge(path, s, linkRights, false)
}

func judge(path string, s winSecurity, rights uint32, inheritOnlyCounts bool) error {
	if !trustedOwners[s.Owner] {
		owner := s.Owner
		if owner == "" {
			owner = "an owner that cannot be read"
		}
		return fmt.Errorf("%s is owned by %s, not SYSTEM, Administrators or TrustedInstaller; refusing to install under it", path, owner)
	}
	for _, a := range s.ACEs {
		if a.InheritOnly && !inheritOnlyCounts {
			continue
		}
		if a.Mask&rights != 0 && !trustedWriters[a.SID] {
			who := a.SID
			if who == "" {
				who = "an entry that cannot be read"
			}
			return fmt.Errorf("%s lets %s change it (access mask %#x); refusing to install under it", path, who, a.Mask)
		}
	}
	return nil
}
