//go:build windows

package privileged

import (
	"errors"
	"fmt"
	"net"
	"runtime"

	"golang.org/x/sys/windows"
)

// pipeHandle reads the HANDLE under a connection go-winio made. Its pipe types
// are unexported, but each embeds a file with an Fd method, so the handle is
// reached through that method rather than through a type the package might
// rename. Anything else is not a pipe this transport made, and is refused.
func pipeHandle(c net.Conn) (windows.Handle, error) {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return 0, errors.New("a peer's identity can only be read from a named pipe")
	}
	return windows.Handle(f.Fd()), nil
}

// peerOf reads who connected from the connection's own security context
// (review M1): the client dials at identification level (Dial), and the token
// read here is the one the client presented at connect time, the one Windows
// checked the pipe's DACL against. A process's primary token is not that
// token: a service impersonating a user dials as the user, and must not be
// taken for itself. Nor is a pid looked up, so no pid can be reused under it.
func peerOf(sock net.Conn) (Peer, error) {
	h, err := pipeHandle(sock)
	if err != nil {
		return Peer{UID: -1}, err
	}
	t, err := readClientToken(h)
	if err != nil {
		return Peer{UID: -1}, err
	}
	return peerFromToken(t)
}

// readClientToken is a seam over impersonating the pipe's client, so a test
// can answer for a token it cannot make.
var readClientToken = clientTokenOf

var procImpersonateNamedPipeClient = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

// clientTokenOf impersonates the client of the pipe h on a locked OS thread,
// opens the thread's token, and reverts before anything else is done: the
// impersonation covers ImpersonateNamedPipeClient, OpenThreadToken and
// RevertToSelf and nothing more, and is reverted on every path. The token is
// read after the revert. A thread whose revert fails is left locked, so the
// runtime ends it with this goroutine instead of running other code as the
// client. A client that dialed at SECURITY_ANONYMOUS has a token that cannot
// be opened (ERROR_CANT_OPEN_ANONYMOUS) and is answered as anonymous.
func clientTokenOf(h windows.Handle) (clientToken, error) {
	runtime.LockOSThread()
	if r, _, e := procImpersonateNamedPipeClient.Call(uintptr(h)); r == 0 {
		// A failed impersonation leaves the thread as it was; revert anyway.
		if rerr := windows.RevertToSelf(); rerr != nil {
			return clientToken{}, fmt.Errorf("reverting after a failed impersonation: %w", rerr)
		}
		runtime.UnlockOSThread()
		return clientToken{}, fmt.Errorf("impersonating the pipe's client: %w", e)
	}
	var tok windows.Token
	// openAsSelf: the token is opened with the service's own rights, not the
	// client's.
	oerr := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &tok)
	if rerr := windows.RevertToSelf(); rerr != nil {
		if oerr == nil {
			_ = tok.Close()
		}
		return clientToken{}, fmt.Errorf("reverting from the pipe client's identity: %w", rerr)
	}
	runtime.UnlockOSThread()
	if errors.Is(oerr, windows.ERROR_CANT_OPEN_ANONYMOUS) {
		return clientToken{Anonymous: true}, nil
	}
	if oerr != nil {
		return clientToken{}, fmt.Errorf("opening the pipe client's token: %w", oerr)
	}
	defer tok.Close()
	sid, err := tokenSID(tok)
	if err != nil {
		return clientToken{}, fmt.Errorf("reading the pipe client's user: %w", err)
	}
	t := clientToken{SID: sid, Elevated: tok.IsElevated()}
	tg, err := tok.GetTokenGroups()
	if err != nil {
		return clientToken{}, fmt.Errorf("reading the pipe client's groups: %w", err)
	}
	for _, g := range tg.AllGroups() {
		t.Groups = append(t.Groups, tokenGroup{SID: g.Sid.String(), Attrs: g.Attributes})
	}
	return t, nil
}

// tokenSID is a token's user, as a string SID.
func tokenSID(tok windows.Token) (string, error) {
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	sid := u.User.Sid.String()
	if sid == "" {
		return "", errors.New("the token's user SID does not convert to a string")
	}
	return sid, nil
}

// tokenIsAdmin reads the Administrators group from the token's own group list.
// Token.IsMember (CheckTokenMembership) would answer the same, but only for an
// impersonation token, so it would need TOKEN_DUPLICATE and a DuplicateTokenEx
// first; reading the groups needs only TOKEN_QUERY, and the rule over them —
// enabled and not deny-only — is adminGroupEnabled, which any host can test.
func tokenIsAdmin(tok windows.Token) (bool, error) {
	tg, err := tok.GetTokenGroups()
	if err != nil {
		return false, err
	}
	all := tg.AllGroups()
	groups := make([]tokenGroup, 0, len(all))
	for _, g := range all {
		groups = append(groups, tokenGroup{SID: g.Sid.String(), Attrs: g.Attributes})
	}
	return adminGroupEnabled(groups), nil
}

// serverTrusted is the client's check that the pipe it reached is the
// installed service's: the pipe is owned by LocalSystem. It is a seam because
// a test process is not LocalSystem and still has to drive a real pipe; the
// real check is tested on its own.
var serverTrusted = checkPipeOwner

// checkPipeOwner reads the owner of the pipe from the client's connected
// handle and refuses it unless it is LocalSystem.
//
// The owner answers for every instance, because all instances of a pipe share
// one security descriptor, set by whoever created the first. A user cannot
// create a kernel object owned by LocalSystem, so a user who takes the name
// before the service starts owns the pipe and is refused; and while the
// service holds the name, pipeDACL gives users no right to add an instance of
// it. An administrator can do either, and is trusted as root is on unix.
//
// The serving process is not judged: a user may not open a LocalSystem
// process's token, so that check would refuse the real service to every user
// who is not elevated. Its pid only names the server in a refusal.
func checkPipeOwner(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("%w: the owner of the pipe%s cannot be read: %v", ErrUntrusted, servedBy(h), err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return fmt.Errorf("%w: the pipe%s has no owner that can be read", ErrUntrusted, servedBy(h))
	}
	if sid := owner.String(); sid != systemSID {
		return fmt.Errorf("%w: the pipe%s is owned by %s, not LocalSystem", ErrUntrusted, servedBy(h), sid)
	}
	return nil
}

// servedBy names the process serving the pipe for a refusal, or nothing if it
// cannot be read; it decides nothing.
func servedBy(h windows.Handle) string {
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(h, &pid); err != nil {
		return ""
	}
	return fmt.Sprintf(" served by pid %d", pid)
}
