package privileged

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

// Who is on the other end of a broker connection, and the rules that judge it.
// The identity is the OS's, read from the kernel (a socket's credentials, a
// pipe client's process token) and never stated by the peer, so authorizing on
// it authenticates rather than trusts a claim.

// Well-known SIDs the Windows rules name. They are compared as strings because
// that is the form GetTokenUser's and a security descriptor's SIDs reduce to,
// and the form the service's --owner flags are given in.
const (
	systemSID           = "S-1-5-18"     // LocalSystem
	adminsSID           = "S-1-5-32-544" // BUILTIN\Administrators
	creatorOwnerSID     = "S-1-3-0"      // CREATOR OWNER
	trustedInstallerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	anonymousSID        = "S-1-5-7" // NT AUTHORITY\ANONYMOUS LOGON
)

// Peer is who is on the other end of a broker connection. On unix UID is set
// and SID is empty; on Windows SID is the token user's SID, Admin is an
// elevated member of Administrators and System is LocalSystem; UID is -1.
type Peer struct {
	UID           int
	SID           string
	Admin, System bool
}

// Authorizer decides whether a connected peer may drive the broker. The
// installed service's policy is the console owners and the machine's own
// administrator (root; on Windows LocalSystem and an elevated Administrator);
// it is a seam because a broker that trusted every local user would hand one
// user's machine scope to another.
type Authorizer func(Peer) error

// OwnerOnly authorizes root and one owning uid, and no one else. A peer with
// no uid — every Windows peer — is refused whatever owner is given: os.Getuid
// answers -1 on Windows, and -1 matching -1 must not read as ownership.
func OwnerOnly(owner int) Authorizer {
	return func(p Peer) error {
		if p.UID >= 0 && (p.UID == 0 || p.UID == owner) {
			return nil
		}
		return fmt.Errorf("uid %d does not own this machine's noctis scope", p.UID)
	}
}

// Token group attributes (winnt.h), named here so the Administrators rule is
// pure logic that any host can test.
const (
	seGroupEnabled        = 0x4
	seGroupUseForDenyOnly = 0x10
)

// tokenGroup is one group of a Windows access token: its SID and attributes.
type tokenGroup struct {
	SID   string
	Attrs uint32
}

// adminGroupEnabled says whether a token's groups make it an Administrator
// right now. The group has to be enabled and not deny-only: UAC gives an
// administrator's unelevated processes a filtered token that still lists
// Administrators, but only as a deny-only entry, and that process is not
// the machine's administrator.
func adminGroupEnabled(groups []tokenGroup) bool {
	for _, g := range groups {
		if g.SID == adminsSID && g.Attrs&seGroupEnabled != 0 && g.Attrs&seGroupUseForDenyOnly == 0 {
			return true
		}
	}
	return false
}

// clientToken is what a Windows pipe client's own token says, read at
// identification level on the server (review M1): the user, whether the token
// is elevated, and its groups. Anonymous is a client that dialed at
// SECURITY_ANONYMOUS, whose token cannot be opened.
type clientToken struct {
	SID       string
	Elevated  bool
	Groups    []tokenGroup
	Anonymous bool
}

// errAnonymousClient is a client that did not identify itself: a noctis from
// before the service read the connection's own token.
var errAnonymousClient = errors.New("the client connected without identifying itself (an older noctis); " +
	"update noctis to the build of the installed service")

// peerFromToken is the Peer a client's token makes: LocalSystem by its SID,
// an administrator only when elevated with the Administrators group enabled.
// A client with no identity is refused.
func peerFromToken(t clientToken) (Peer, error) {
	if t.Anonymous || t.SID == anonymousSID {
		return Peer{UID: -1}, errAnonymousClient
	}
	if t.SID == "" {
		return Peer{UID: -1}, errors.New("the client's token names no user")
	}
	p := Peer{UID: -1, SID: t.SID, System: t.SID == systemSID}
	p.Admin = t.Elevated && adminGroupEnabled(t.Groups)
	return p, nil
}

// Conn is a live connection to a broker: the protocol client, and the socket or
// pipe to close when the owner is done with it.
type Conn struct {
	*Client
	sock net.Conn
}

// Close ends the connection. The broker treats the close as its owner going and
// recovers whatever was applied under it.
func (c *Conn) Close() error { return c.sock.Close() }

// ServeListener accepts owners on l and serves each connection over the
// protocol, refusing any peer the authorizer rejects. It returns when l stops
// accepting — a closed listener is the service shutting down.
func ServeListener(l net.Listener, eff Effects, auth Authorizer) error {
	b := NewBroker(eff)
	for {
		sock, err := l.Accept()
		if err != nil {
			return err
		}
		go serveOne(b, sock, auth)
	}
}

// serveOne authenticates one peer and then serves it. A refusal is answered
// with a denied response before the close, so the client reports why rather
// than reporting a broken pipe. A peer whose identity cannot be read is
// refused the same way: a connection that cannot be judged is not served.
func serveOne(b *Broker, sock net.Conn, auth Authorizer) {
	defer sock.Close()
	p, err := peerOf(sock)
	if err != nil {
		refuse(sock, err.Error())
		return
	}
	if auth != nil {
		if err := auth(p); err != nil {
			refuse(sock, err.Error())
			return
		}
	}
	_ = b.serve(sock, p.Admin || p.System)
}

// refusalBudget bounds each step of a refusal where the peer's request is read
// first: that read, then the write of the denial. A var so a test can shorten
// it.
var refusalBudget = 5 * time.Second

// refuse answers a refused peer with the denied response.
//
// Where the transport has no write buffer (readBeforeDenial: a Windows named
// pipe, which go-winio creates with none), a write completes only once the
// other end reads. A client always writes its request before it reads, so a
// denial written first meets that request's write and both block for good: a
// refused client hung instead of being told why (measured on Windows 11
// arm64). So there the peer's first request is read, and discarded, before
// the denial is written, each step bounded by refusalBudget, so a peer that
// never writes, or writes a frame the reader refuses and keeps writing,
// cannot hold the service's goroutine.
func refuse(sock net.Conn, msg string) {
	if readBeforeDenial {
		_ = sock.SetReadDeadline(time.Now().Add(refusalBudget))
		var discard json.RawMessage
		_ = readFrame(sock, &discard)
		_ = sock.SetWriteDeadline(time.Now().Add(refusalBudget))
	}
	_ = writeFrame(sock, deniedResponse(msg))
}

// deniedResponse is the one frame a refused peer gets. It carries no id, so a
// client's do loop reads it as an answer to nothing and ends on the close; the
// message is what a diagnostic prints.
func deniedResponse(msg string) Response {
	return Response{Phase: PhaseError, Error: &Error{Code: CodeDenied, Message: msg}}
}
