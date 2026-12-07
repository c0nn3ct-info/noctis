package service

import (
	"strings"
	"testing"
)

const (
	sidUsers     = "S-1-5-32-545"
	sidAuthUsers = "S-1-5-11"
	sidEveryone  = "S-1-1-0"
	sidSomeUser  = "S-1-5-21-1-2-3-1001"
	sidAppPkgs   = "S-1-15-2-1"
)

// Stock Windows 11 descriptors (icacls on a fresh install), as the rules see them.
var (
	// C:\ : Authenticated Users may add a directory, and modify what they make.
	stockDriveRoot = winSecurity{Owner: sidTrustedInstaller, ACEs: []winACE{
		{SID: sidAdministrators, Mask: 0x1f01ff}, {SID: sidSystem, Mask: 0x1f01ff},
		{SID: sidUsers, Mask: 0x1200a9},
		{SID: sidAuthUsers, Mask: 0x1301bf, InheritOnly: true},
		{SID: sidAuthUsers, Mask: rightAppendData},
	}}
	// C:\Program Files: TrustedInstaller's; CREATOR OWNER full on what is made inside.
	stockProgramFiles = winSecurity{Owner: sidTrustedInstaller, ACEs: []winACE{
		{SID: sidTrustedInstaller, Mask: 0x1f01ff}, {SID: sidTrustedInstaller, Mask: rightGenericAll, InheritOnly: true},
		{SID: sidSystem, Mask: 0x1301bf}, {SID: sidSystem, Mask: rightGenericAll, InheritOnly: true},
		{SID: sidAdministrators, Mask: 0x1301bf}, {SID: sidAdministrators, Mask: rightGenericAll, InheritOnly: true},
		{SID: sidUsers, Mask: 0x1200a9}, {SID: sidUsers, Mask: 0xa0000000, InheritOnly: true},
		{SID: sidCreatorOwner, Mask: rightGenericAll, InheritOnly: true},
		{SID: sidAppPkgs, Mask: 0x1200a9},
	}}
	// C:\ProgramData: Users may create files and folders, and write their
	// attributes, in it and in every folder below that inherits.
	stockProgramData = winSecurity{Owner: sidSystem, ACEs: []winACE{
		{SID: sidSystem, Mask: 0x1f01ff}, {SID: sidAdministrators, Mask: 0x1f01ff},
		{SID: sidCreatorOwner, Mask: rightGenericAll, InheritOnly: true},
		{SID: sidUsers, Mask: 0x1200a9},
		{SID: sidUsers, Mask: rightWriteData | rightAppendData | rightWriteEA | rightWriteAttrs},
	}}
	// What libexecSDDL gives the installer's own directory.
	installedLibexec = winSecurity{Owner: sidAdministrators, ACEs: []winACE{
		{SID: sidSystem, Mask: rightGenericAll}, {SID: sidAdministrators, Mask: rightGenericAll},
		{SID: sidUsers, Mask: 0xa0000000}, // GENERIC_READ | GENERIC_EXECUTE
	}}
)

func TestStockAncestorsPass(t *testing.T) {
	for name, s := range map[string]winSecurity{`C:\`: stockDriveRoot, `C:\Program Files`: stockProgramFiles, `C:\ProgramData`: stockProgramData} {
		if err := judgeAncestor(name, s); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// ProgramData is a fine place to be under and no place to be: a directory
// with its rights is one any user could have filled.
func TestStockAncestorsAreNoLeaves(t *testing.T) {
	if err := judgeLeaf(`C:\ProgramData`, stockProgramData); err == nil || !strings.Contains(err.Error(), sidUsers) {
		t.Errorf("ProgramData's rights passed as a leaf: %v", err)
	}
	if err := judgeLeaf(`C:\`, stockDriveRoot); err == nil {
		t.Error("the drive root's rights passed as a leaf")
	}
}

func TestInstalledDirectoryIsALeaf(t *testing.T) {
	if err := judgeLeaf("libexec", installedLibexec); err != nil {
		t.Fatal(err)
	}
	state := winSecurity{Owner: sidAdministrators, ACEs: installedLibexec.ACEs[:2]}
	if err := judgeLeaf("state", state); err != nil {
		t.Fatal(err)
	}
	// SYSTEM and TrustedInstaller own as well as Administrators do.
	for _, owner := range []string{sidSystem, sidTrustedInstaller} {
		s := installedLibexec
		s.Owner = owner
		if err := judgeLeaf("libexec", s); err != nil {
			t.Errorf("owner %s: %v", owner, err)
		}
	}
}

func TestLeafRefusals(t *testing.T) {
	with := func(f func(*winSecurity)) winSecurity {
		s := installedLibexec
		s.ACEs = append([]winACE(nil), s.ACEs...)
		f(&s)
		return s
	}
	for name, tc := range map[string]struct {
		s    winSecurity
		want string
	}{
		"user owner":       {with(func(s *winSecurity) { s.Owner = sidSomeUser }), "owned by " + sidSomeUser},
		"unreadable owner": {with(func(s *winSecurity) { s.Owner = "" }), "cannot be read"},
		"reparse point":    {with(func(s *winSecurity) { s.Reparse = true }), "reparse point"},
		"users add file":   {with(func(s *winSecurity) { s.ACEs = append(s.ACEs, winACE{SID: sidUsers, Mask: rightWriteData}) }), sidUsers},
		"users add subdir": {with(func(s *winSecurity) { s.ACEs = append(s.ACEs, winACE{SID: sidUsers, Mask: rightAppendData}) }), sidUsers},
		"attributes":       {with(func(s *winSecurity) { s.ACEs = append(s.ACEs, winACE{SID: sidAuthUsers, Mask: rightWriteAttrs}) }), sidAuthUsers},
		"delete":           {with(func(s *winSecurity) { s.ACEs = append(s.ACEs, winACE{SID: sidEveryone, Mask: rightDelete}) }), sidEveryone},
		"write dac":        {with(func(s *winSecurity) { s.ACEs = append(s.ACEs, winACE{SID: sidSomeUser, Mask: rightWriteDAC}) }), sidSomeUser},
		"generic write":    {with(func(s *winSecurity) { s.ACEs = append(s.ACEs, winACE{SID: sidSomeUser, Mask: rightGenericW}) }), sidSomeUser},
		"inherit-only": {with(func(s *winSecurity) {
			s.ACEs = append(s.ACEs, winACE{SID: sidUsers, Mask: 0x1301bf, InheritOnly: true})
		}), sidUsers},
		"unreadable entry":  {with(func(s *winSecurity) { s.ACEs = append(s.ACEs, winACE{Mask: ^uint32(0)}) }), "cannot be read"},
		"null dacl as such": {with(func(s *winSecurity) { s.ACEs = []winACE{{SID: sidEveryone, Mask: ^uint32(0)}} }), sidEveryone},
	} {
		err := judgeLeaf("p", tc.s)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	// Reading and running are fine; so is CREATOR OWNER.
	ok := with(func(s *winSecurity) {
		s.ACEs = append(s.ACEs, winACE{SID: sidUsers, Mask: 0x1200a9}, winACE{SID: sidCreatorOwner, Mask: rightGenericAll, InheritOnly: true})
	})
	if err := judgeLeaf("p", ok); err != nil {
		t.Error(err)
	}
}

func TestAncestorRefusals(t *testing.T) {
	for name, ace := range map[string]winACE{
		"delete child": {SID: sidUsers, Mask: rightDeleteChild},
		"delete":       {SID: sidAuthUsers, Mask: rightDelete},
		"write dac":    {SID: sidEveryone, Mask: rightWriteDAC},
		"write owner":  {SID: sidSomeUser, Mask: rightWriteOwner},
		"generic all":  {SID: sidSomeUser, Mask: rightGenericAll},
		"maximum":      {SID: sidSomeUser, Mask: rightMaxAllowed},
	} {
		s := stockProgramFiles
		s.ACEs = append(append([]winACE(nil), s.ACEs...), ace)
		if err := judgeAncestor(`C:\Program Files`, s); err == nil || !strings.Contains(err.Error(), ace.SID) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// An inherit-only entry grants nothing on the directory itself.
	s := stockProgramFiles
	s.ACEs = append(append([]winACE(nil), s.ACEs...), winACE{SID: sidUsers, Mask: rightGenericAll, InheritOnly: true})
	if err := judgeAncestor(`C:\Program Files`, s); err != nil {
		t.Error(err)
	}
	s = stockProgramFiles
	s.Owner = sidSomeUser
	if err := judgeAncestor(`C:\Program Files`, s); err == nil {
		t.Error("a user's directory on the way passed")
	}
	s = stockProgramFiles
	s.Reparse = true
	if err := judgeAncestor(`C:\Program Files`, s); err == nil {
		t.Error("a reparse point passed as a plain directory")
	}
}

// A link on the way may be read by anyone, but rewritten by nobody else.
func TestLinkRule(t *testing.T) {
	link := winSecurity{Reparse: true, Owner: sidSystem, ACEs: []winACE{
		{SID: sidSystem, Mask: 0x1f01ff}, {SID: sidAdministrators, Mask: 0x1f01ff}, {SID: sidEveryone, Mask: 0x1200a9},
	}}
	if err := judgeLink("l", link); err != nil {
		t.Fatal(err)
	}
	for _, mask := range []uint32{rightWriteData, rightWriteAttrs, rightDelete, rightGenericW} {
		s := link
		s.ACEs = append(append([]winACE(nil), s.ACEs...), winACE{SID: sidUsers, Mask: mask})
		if err := judgeLink("l", s); err == nil {
			t.Errorf("mask %#x passed", mask)
		}
	}
}
