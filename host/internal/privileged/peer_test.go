package privileged

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

// OwnerOnly judges a peer by its uid, and a peer with no uid — every Windows
// peer reads -1 — is never the owner, even when the owner given is -1 too
// (os.Getuid's answer on Windows).
func TestOwnerOnlyPeer(t *testing.T) {
	auth := OwnerOnly(501)
	for _, p := range []Peer{{UID: 0}, {UID: 501}} {
		if err := auth(p); err != nil {
			t.Errorf("%+v was refused: %v", p, err)
		}
	}
	for _, p := range []Peer{{UID: 502}, {UID: -1}, {UID: -1, SID: "S-1-5-18", System: true, Admin: true}} {
		if err := auth(p); err == nil {
			t.Errorf("%+v was authorized", p)
		}
	}
	if err := OwnerOnly(-1)(Peer{UID: -1, SID: "S-1-5-21-1-2-3-1001"}); err == nil {
		t.Error("a peer with no uid matched an owner with no uid")
	}
}

// The Administrators group counts only when it is enabled: a UAC-filtered
// token carries it as deny-only, and that user is not elevated.
func TestAdminGroupEnabled(t *testing.T) {
	for name, tc := range map[string]struct {
		groups []tokenGroup
		want   bool
	}{
		"enabled":          {[]tokenGroup{{"S-1-5-32-545", seGroupEnabled}, {adminsSID, seGroupEnabled | 0x3}}, true},
		"deny-only":        {[]tokenGroup{{adminsSID, seGroupUseForDenyOnly}}, false},
		"enabled and deny": {[]tokenGroup{{adminsSID, seGroupEnabled | seGroupUseForDenyOnly}}, false},
		"not enabled":      {[]tokenGroup{{adminsSID, 0x3}}, false},
		"absent":           {[]tokenGroup{{"S-1-5-32-545", seGroupEnabled}}, false},
		"none":             {nil, false},
	} {
		if got := adminGroupEnabled(tc.groups); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// A named pipe is trusted as far as existing goes; who serves it is proved at
// the dial. The unix rules are untouched for a socket.
func TestCheckEndpointPipe(t *testing.T) {
	if err := CheckEndpoint(EndpointInfo{Pipe: true, OwnerUID: -1, DirOwnerUID: -1}); err != nil {
		t.Errorf("a pipe was refused: %v", err)
	}
	if err := CheckEndpoint(EndpointInfo{}); !errors.Is(err, ErrUntrusted) {
		t.Errorf("neither a socket nor a pipe: %v", err)
	}
}

// The Windows state directory: owned by SYSTEM or Administrators, and no
// write, modify or delete right for anyone but those two, TrustedInstaller and
// CREATOR OWNER.
func TestCheckStateDirACL(t *testing.T) {
	secure := func() StateInfo {
		return StateInfo{Dir: true, ACL: true, OwnerSID: adminsSID, Allowed: []DACLEntry{
			{SID: systemSID, Mask: 0x1f01ff}, {SID: adminsSID, Mask: 0x1f01ff}, {SID: trustedInstallerSID, Mask: 0x1f01ff},
			{SID: creatorOwnerSID, Mask: 0x10000000}, {SID: "S-1-5-32-545", Mask: 0x1200a9}, {SID: "S-1-5-11", Mask: 0x1200a9},
		}}
	}
	if err := CheckStateDir(secure()); err != nil {
		t.Errorf("a secure directory was refused: %v", err)
	}
	ownedBySystem := secure()
	ownedBySystem.OwnerSID = systemSID
	if err := CheckStateDir(ownedBySystem); err != nil {
		t.Errorf("a SYSTEM-owned directory was refused: %v", err)
	}
	for name, mutate := range map[string]func(*StateInfo){
		"not a directory": func(i *StateInfo) { i.Dir = false },
		"user owner":      func(i *StateInfo) { i.OwnerSID = "S-1-5-21-1-2-3-1001" },
		"no owner":        func(i *StateInfo) { i.OwnerSID = "" },
		"users modify":    func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-5-32-545", Mask: 0x1301bf}) },
		"users add file":  func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-5-32-545", Mask: 0x2}) },
		"users subdir":    func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-5-32-545", Mask: 0x4}) },
		"delete child":    func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-5-11", Mask: 0x40}) },
		"delete":          func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-5-11", Mask: 0x10000}) },
		"write dac":       func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-1-0", Mask: 0x40000}) },
		"write owner":     func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-1-0", Mask: 0x80000}) },
		"generic write":   func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-1-0", Mask: 0x40000000}) },
		"generic all":     func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-5-11", Mask: 0x10000000}) },
		"unreadable ace":  func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "", Mask: ^uint32(0)}) },
		"inherit-only": func(i *StateInfo) {
			i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-5-11", Mask: 0x1301bf, InheritOnly: true})
		},
		"owner rights": func(i *StateInfo) { i.Allowed = append(i.Allowed, DACLEntry{SID: "S-1-3-4", Mask: 0x2}) },
	} {
		info := secure()
		mutate(&info)
		if err := CheckStateDir(info); !errors.Is(err, ErrUnsafeState) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The unix rules still judge a value with no ACL, whatever the SID fields say.
func TestCheckStateDirUnixShapeUnchanged(t *testing.T) {
	if err := CheckStateDir(StateInfo{Dir: true, OwnerUID: 0, Mode: fs.ModeDir | 0o700, OwnerSID: "S-1-5-21-1-2-3-1001"}); err != nil {
		t.Errorf("a root 0700 directory was refused: %v", err)
	}
	if err := CheckStateDir(StateInfo{Dir: true, OwnerUID: 501, Mode: fs.ModeDir | 0o700, OwnerSID: systemSID}); !errors.Is(err, ErrUnsafeState) {
		t.Errorf("a user's directory passed on a SID: %v", err)
	}
}

// Review M1: a Windows peer is who the connection's own security context says,
// read from the client's token at identification level. Each answer of that
// token maps to one Peer, and an anonymous client (an older CLI, which dialed
// at SECURITY_ANONYMOUS) is refused with advice to update.
func TestPeerFromClientToken(t *testing.T) {
	const user = "S-1-5-21-1-2-3-1001"
	admins := []tokenGroup{{adminsSID, seGroupEnabled}}
	for name, tc := range map[string]struct {
		in   clientToken
		want Peer
	}{
		"a user":                  {clientToken{SID: user}, Peer{UID: -1, SID: user}},
		"an elevated admin":       {clientToken{SID: user, Elevated: true, Groups: admins}, Peer{UID: -1, SID: user, Admin: true}},
		"a filtered admin":        {clientToken{SID: user, Groups: admins}, Peer{UID: -1, SID: user}},
		"elevated, deny-only":     {clientToken{SID: user, Elevated: true, Groups: []tokenGroup{{adminsSID, seGroupUseForDenyOnly}}}, Peer{UID: -1, SID: user}},
		"LocalSystem":             {clientToken{SID: systemSID, Elevated: true, Groups: admins}, Peer{UID: -1, SID: systemSID, System: true, Admin: true}},
		"LocalSystem by SID only": {clientToken{SID: systemSID}, Peer{UID: -1, SID: systemSID, System: true}},
	} {
		got, err := peerFromToken(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, tc.want)
		}
	}
	for name, in := range map[string]clientToken{
		"anonymous level":     {Anonymous: true},
		"the anonymous logon": {SID: anonymousSID},
		"no user":             {},
	} {
		p, err := peerFromToken(in)
		if err == nil || p.SID != "" || p.Admin || p.System {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
	}
	if _, err := peerFromToken(clientToken{Anonymous: true}); err == nil || !strings.Contains(err.Error(), "update") {
		t.Errorf("an anonymous client is not told to update: %v", err)
	}
}
