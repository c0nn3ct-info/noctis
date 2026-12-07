//go:build windows

package privileged

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

var pipeSeq atomic.Int64

// testPipe is a pipe name of this test process's own, so parallel packages and
// a service installed on the machine never answer each other.
func testPipe(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf(`\\.\pipe\noctis-test-%d-%d`, os.Getpid(), pipeSeq.Add(1))
}

// listenTest opens a pipe this test process can serve and serves it with auth
// until the test ends.
func listenTest(t *testing.T, eff Effects, auth Authorizer) string {
	t.Helper()
	servableBySelf(t)
	path := testPipe(t)
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go ServeListener(l, eff, auth)
	return path
}

// servableBySelf adds this test process's user to the pipe's descriptor with
// every right. Serving takes a new instance of the pipe per client, and
// pipeDACL leaves users without the right to create one, so a test that is not
// an administrator could create its pipe but never serve on it. The owner is
// still the default: the test's, never LocalSystem.
func servableBySelf(t *testing.T) {
	t.Helper()
	sid, _, _ := self(t)
	old := pipeSecurity
	t.Cleanup(func() { pipeSecurity = old })
	pipeSecurity = func() (string, error) {
		sddl, err := old()
		return sddl + "(A;;GA;;;" + sid + ")", err
	}
}

// dialRaw connects to a pipe the way Dial does, without the trust check, for a
// test that reads the pipe itself.
func dialRaw(t *testing.T, path string) (net.Conn, windows.Handle) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sock, err := winio.DialPipeAccess(ctx, path, pipeUserAccess)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.Close() })
	h, err := pipeHandle(sock)
	if err != nil {
		t.Fatal(err)
	}
	return sock, h
}

// pipeOwnerOf reads a pipe's owner from a connected handle.
func pipeOwnerOf(t *testing.T, h windows.Handle) string {
	t.Helper()
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		t.Fatalf("no owner: %v", err)
	}
	return owner.String()
}

// self is this test process's own identity, read from its own token.
func self(t *testing.T) (sid string, elevated, admin bool) {
	t.Helper()
	tok := windows.GetCurrentProcessToken()
	sid, err := tokenSID(tok)
	if err != nil {
		t.Fatal(err)
	}
	elevated = tok.IsElevated()
	if elevated {
		if admin, err = tokenIsAdmin(tok); err != nil {
			t.Fatal(err)
		}
	}
	return sid, elevated, admin
}

// trustOwnProcess replaces the server check with one that accepts this
// process as the server: the test cannot run its listener as LocalSystem, and
// what it proves is the rest of the transport. The real check has its own test.
func trustOwnProcess(t *testing.T) {
	t.Helper()
	old := serverTrusted
	t.Cleanup(func() { serverTrusted = old })
	serverTrusted = func(h windows.Handle) error {
		var pid uint32
		if err := windows.GetNamedPipeServerProcessId(h, &pid); err != nil {
			return err
		}
		if int(pid) != os.Getpid() {
			return fmt.Errorf("%w: served by pid %d, not the test", ErrUntrusted, pid)
		}
		return nil
	}
}

// The whole transport over a real pipe: the service accepts, reads the peer
// from the client process's token, and serves the protocol; Dial hands back a
// working client.
func TestPipeServesAnOwner(t *testing.T) {
	trustOwnProcess(t)
	sid, _, admin := self(t)
	var mu sync.Mutex
	var seen []Peer
	path := listenTest(t, nil, func(p Peer) error {
		mu.Lock()
		seen = append(seen, p)
		mu.Unlock()
		if p.SID != sid {
			return fmt.Errorf("peer %s is not the test's %s", p.SID, sid)
		}
		return nil
	})
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Status(); err != nil {
		t.Errorf("status over the pipe: %v", err)
	}
	if err := c.AcquireScope("m", ScopeSpec{Kind: "proxy"}); err != nil {
		t.Fatalf("acquire over the pipe: %v", err)
	}
	var perr *Error
	err = c.ApplyProxy("m", ProxySpec{HTTPHost: "127.0.0.1", HTTPPort: 1081})
	if !errors.As(err, &perr) || perr.Code != CodeUnsupported {
		t.Errorf("apply over the pipe: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 {
		t.Fatalf("the authorizer saw %d peers: %+v", len(seen), seen)
	}
	p := seen[0]
	if p.UID != -1 || p.SID != sid || p.System != (sid == systemSID) || p.Admin != admin {
		t.Errorf("peer %+v; the test is %s, admin %v", p, sid, admin)
	}
}

// A peer whose SID is not an owner gets a denied answer and the pipe closed.
func TestPipeDeniesAForeignPeer(t *testing.T) {
	trustOwnProcess(t)
	path := listenTest(t, nil, func(p Peer) error {
		if p.SID == "S-1-5-21-1-2-3-1001" {
			return nil
		}
		return fmt.Errorf("%s is not an owner", p.SID)
	})
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var perr *Error
	if _, err := c.Status(); !errors.As(err, &perr) || perr.Code != CodeDenied {
		t.Errorf("a refused peer got %v", err)
	}
}

// peerOf answers only for a pipe go-winio made; anything else cannot be
// authenticated, and serveOne turns that into a denial rather than serving
// blind. net.Pipe has no buffer, like a named pipe: the client writes its
// request first, as a real one does, and still gets the denial.
func TestPeerOfNeedsAPipe(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, err := peerOf(a); err == nil {
		t.Error("an in-memory pipe reported a peer")
	}
	go serveOne(NewBroker(nil), b, nil)
	var perr *Error
	if _, err := NewClient(a).Status(); !errors.As(err, &perr) || perr.Code != CodeDenied {
		t.Errorf("an unauthenticated peer got %v", err)
	}
}

// A refused peer that never writes is still answered, once the refusal's
// budget is spent, and the service's goroutine ends.
func TestRefusalOfASilentPeerIsBounded(t *testing.T) {
	old := refusalBudget
	refusalBudget = 200 * time.Millisecond
	t.Cleanup(func() { refusalBudget = old })
	a, b := net.Pipe()
	defer a.Close()
	done := make(chan struct{})
	go func() {
		serveOne(NewBroker(nil), b, nil)
		close(done)
	}()
	var resp Response
	if err := readFrame(a, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Code != CodeDenied {
		t.Errorf("a silent refused peer got %+v", resp)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the refusal of a silent peer never ended")
	}
}

// The real server check refuses a pipe owned by anyone but LocalSystem — here
// one the test process created, so owned by the test's user (or by
// Administrators, the default owner of an elevated token) — and Dial closes it
// unspoken to.
func TestServerTrustRefusesAUserOwnedPipe(t *testing.T) {
	sid, _, _ := self(t)
	if sid == systemSID {
		t.Skip("the test runs as LocalSystem, so its own pipe is trusted")
	}
	path := listenTest(t, nil, nil)
	_, h := dialRaw(t, path)
	owner := pipeOwnerOf(t, h)
	if owner != sid && owner != adminsSID {
		t.Fatalf("the test's pipe is owned by %s; the test is %s", owner, sid)
	}
	if err := serverTrusted(h); !errors.Is(err, ErrUntrusted) || !strings.Contains(err.Error(), owner) {
		t.Errorf("the server check passed a pipe owned by %s: %v", owner, err)
	}
	_, err := Dial(path)
	if !errors.Is(err, ErrUntrusted) || !strings.Contains(err.Error(), owner) ||
		!strings.Contains(err.Error(), strconv.Itoa(os.Getpid())) {
		t.Errorf("dialling a user-owned pipe: %v", err)
	}
}

// pipeUserAccess is read and write without FILE_CREATE_PIPE_INSTANCE, and it
// is what pipeDACL grants authenticated users; LocalSystem owns the pipe.
func TestPipeUserAccessMask(t *testing.T) {
	want := uint32(windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE) &^ windows.FILE_APPEND_DATA
	if pipeUserAccess != want {
		t.Errorf("pipeUserAccess is %#x, want %#x", pipeUserAccess, want)
	}
	for name, bit := range map[string]uint32{
		"FILE_READ_DATA": windows.FILE_READ_DATA, "FILE_WRITE_DATA": windows.FILE_WRITE_DATA,
		"READ_CONTROL": windows.READ_CONTROL, "SYNCHRONIZE": windows.SYNCHRONIZE,
	} {
		if pipeUserAccess&bit == 0 {
			t.Errorf("pipeUserAccess %#x lacks %s", pipeUserAccess, name)
		}
	}
	// FILE_APPEND_DATA is FILE_CREATE_PIPE_INSTANCE on a pipe.
	if pipeUserAccess&windows.FILE_APPEND_DATA != 0 {
		t.Errorf("pipeUserAccess %#x lets users create pipe instances", pipeUserAccess)
	}
	sd, err := windows.SecurityDescriptorFromString(pipeOwner + pipeDACL)
	if err != nil {
		t.Fatal(err)
	}
	if owner, _, err := sd.Owner(); err != nil || owner == nil || owner.String() != systemSID {
		t.Errorf("pipe owner %v, %v; want LocalSystem", owner, err)
	}
	entries, err := daclAllows(sd)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.SID == authenticatedUsersSID && e.Mask != pipeUserAccess {
			t.Errorf("pipeDACL gives authenticated users %#x, want %#x", e.Mask, pipeUserAccess)
		}
	}
}

// Only LocalSystem names itself the pipe's owner; any other creator leaves the
// owner to its token, because naming LocalSystem would fail.
func TestDefaultPipeSecurity(t *testing.T) {
	sid, _, _ := self(t)
	got, err := defaultPipeSecurity()
	if err != nil {
		t.Fatal(err)
	}
	want := pipeDACL
	if sid == systemSID {
		want = pipeOwner + pipeDACL
	}
	if got != want {
		t.Errorf("pipe descriptor %q for %s, want %q", got, sid, want)
	}
}

// A user who is not an administrator cannot add an instance to a pipe created
// with the real descriptor, though they could connect to it. The same call
// succeeds when the descriptor gives the user every right, so the refusal is
// the DACL's, not a mismatch in how the instance is asked for.
func TestUsersCannotAddPipeInstances(t *testing.T) {
	if sid, elevated, admin := self(t); sid == systemSID || (elevated && admin) {
		t.Skip("SYSTEM and administrators hold FILE_CREATE_PIPE_INSTANCE on the pipe")
	}
	addInstance := func(path string) error {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		// The shape go-winio creates instances in: byte mode, remote clients
		// rejected, unlimited instances.
		h, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX,
			windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
			windows.PIPE_UNLIMITED_INSTANCES, 0, 0, 0, nil)
		if err != nil {
			return err
		}
		return windows.CloseHandle(h)
	}

	path := testPipe(t)
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := addInstance(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Errorf("adding an instance to the real pipe: %v, want access denied", err)
	}

	servableBySelf(t)
	control := testPipe(t)
	lc, err := Listen(control)
	if err != nil {
		t.Fatal(err)
	}
	defer lc.Close()
	if err := addInstance(control); err != nil {
		t.Errorf("adding an instance with every right: %v", err)
	}
}

// Dialling a pipe nobody holds is no broker, not a fault.
func TestDialAbsentPipe(t *testing.T) {
	if _, err := Dial(testPipe(t)); !errors.Is(err, ErrNoBroker) {
		t.Errorf("dialling nothing: %v", err)
	}
}

// StatEndpoint tells an absent pipe from a present one without connecting.
func TestStatEndpointPipe(t *testing.T) {
	servableBySelf(t)
	path := testPipe(t)
	if _, err := StatEndpoint(path); !errors.Is(err, ErrNoBroker) {
		t.Errorf("an absent pipe: %v", err)
	}
	var served atomic.Int64
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go ServeListener(l, nil, func(Peer) error { served.Add(1); return nil })
	info, err := StatEndpoint(path)
	if err != nil || !info.Pipe {
		t.Fatalf("a listening pipe: %+v, %v", info, err)
	}
	if err := CheckEndpoint(info); err != nil {
		t.Errorf("a present pipe was refused: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if n := served.Load(); n != 0 {
		t.Errorf("the stat connected to the pipe %d time(s)", n)
	}
}

// The pipe carries the real descriptor: owned by LocalSystem when the service
// creates it (by the creator's default owner otherwise), SYSTEM and
// Administrators with every right, authenticated users with pipeUserAccess
// exactly; nobody else. Serving it takes FILE_CREATE_PIPE_INSTANCE, which only
// SYSTEM and Administrators hold, so it runs only as one of them.
func TestPipeSecurityDescriptor(t *testing.T) {
	sid, elevated, admin := self(t)
	if sid != systemSID && !(elevated && admin) {
		t.Skip("serving the real pipe needs LocalSystem or an elevated administrator")
	}
	path := testPipe(t)
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go ServeListener(l, nil, nil)
	_, h := dialRaw(t, path)
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("pipe security descriptor: %s", sd)
	owner := pipeOwnerOf(t, h)
	if sid == systemSID && owner != systemSID {
		t.Errorf("a pipe LocalSystem created is owned by %s", owner)
	}
	if sid != systemSID && owner == systemSID {
		t.Errorf("a pipe %s created is owned by LocalSystem", sid)
	}
	entries, err := daclAllows(sd)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]uint32{}
	for _, e := range entries {
		got[e.SID] |= e.Mask
	}
	if len(got) != 3 || got[systemSID] == 0 || got[adminsSID] == 0 || got[authenticatedUsersSID] == 0 {
		t.Fatalf("pipe DACL grants %v, want SYSTEM, Administrators and Authenticated Users only", got)
	}
	if m := got[authenticatedUsersSID]; m != pipeUserAccess {
		t.Errorf("authenticated users hold %#x on the pipe, want %#x", m, pipeUserAccess)
	}
	for _, sid := range []string{systemSID, adminsSID} {
		if m := got[sid]; m&0x10000000 == 0 && m&0x1f01ff != 0x1f01ff {
			t.Errorf("%s holds only %#x on the pipe", sid, m)
		}
	}
}

const authenticatedUsersSID = "S-1-5-11"

// requireElevated skips a test that sets a directory's owner to
// Administrators, which only an elevated process may do.
func requireElevated(t *testing.T) {
	t.Helper()
	if _, elevated, admin := self(t); !elevated || !admin {
		t.Skip("setting an owner of Administrators needs an elevated administrator")
	}
}

// SecureStateDir makes a directory CheckStateDir accepts; one that is already
// there is secured the same way.
func TestSecureStateDir(t *testing.T) {
	requireElevated(t)
	dir := filepath.Join(t.TempDir(), "Noctis")
	for i := 0; i < 2; i++ {
		if err := SecureStateDir(dir); err != nil {
			t.Fatalf("pass %d: %v", i, err)
		}
		info, err := StatStateDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := CheckStateDir(info); err != nil {
			t.Errorf("pass %d: a secured directory was refused: %v (%+v)", i, err, info)
		}
	}
}

// A secured directory that also lets Users modify it is refused.
func TestStateDirWithUsersModifyIsRefused(t *testing.T) {
	requireElevated(t)
	dir := filepath.Join(t.TempDir(), "Noctis")
	if err := SecureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	// 0x1301bf is the Modify right as icacls grants it.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;0x1301bf;;;BU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	info, err := StatStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckStateDir(info); !errors.Is(err, ErrUnsafeState) {
		t.Errorf("a directory Users can modify: %v (%+v)", err, info)
	}
}

// A directory a user made, under their own temp directory, is theirs and
// refused; a path with nothing at it says the service is not installed.
func TestStatStateDirUserDirectory(t *testing.T) {
	if sid, _, _ := self(t); sid == systemSID {
		t.Skip("a LocalSystem test's temp directory is SYSTEM's")
	}
	dir := t.TempDir()
	info, err := StatStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ACL || info.OwnerSID == "" {
		t.Fatalf("no security descriptor read: %+v", info)
	}
	if err := CheckStateDir(info); !errors.Is(err, ErrUnsafeState) {
		t.Errorf("a user's directory: %v (%+v)", err, info)
	}
	if _, err := StatStateDir(filepath.Join(dir, "absent")); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("an absent directory: %v", err)
	}
}

var procCreateRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

// restrictedSelf is this process's token with Administrators made deny-only,
// as an impersonation token: the same user, no longer an administrator.
func restrictedSelf(t *testing.T) windows.Token {
	t.Helper()
	var proc windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &proc); err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	ba, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	disable := windows.SIDAndAttributes{Sid: ba}
	var restricted windows.Token
	if r, _, e := procCreateRestrictedToken.Call(uintptr(proc), 0, 1, uintptr(unsafe.Pointer(&disable)),
		0, 0, 0, 0, uintptr(unsafe.Pointer(&restricted))); r == 0 {
		t.Fatalf("CreateRestrictedToken: %v", e)
	}
	defer restricted.Close()
	var imp windows.Token
	if err := windows.DuplicateTokenEx(restricted, windows.TOKEN_ALL_ACCESS, nil, windows.SecurityImpersonation,
		windows.TokenImpersonation, &imp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = imp.Close() })
	return imp
}

// Review M1: the service judges the connection's own security context, not
// the client process. An elevated administrator's thread that impersonates a
// token without Administrators dials as that token: the service sees the same
// user, and no administrator, where the process's primary token would have
// made it one.
func TestPipeIdentifiesTheConnectionNotTheProcess(t *testing.T) {
	trustOwnProcess(t)
	sid, _, admin := self(t)
	if !admin {
		t.Skip("needs an elevated administrator, whose process token is one")
	}
	var mu sync.Mutex
	var seen []Peer
	path := listenTest(t, nil, func(p Peer) error {
		mu.Lock()
		seen = append(seen, p)
		mu.Unlock()
		return nil
	})
	imp := restrictedSelf(t)
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // the thread ends with the goroutine, still impersonating or not
		if err := windows.SetThreadToken(nil, imp); err != nil {
			done <- err
			return
		}
		c, err := Dial(path)
		_ = windows.RevertToSelf()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		_, err = c.Status()
		done <- err
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// And dialing as itself, the process is the administrator it is.
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Status(); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("peers %+v", seen)
	}
	if seen[0].SID != sid || seen[0].Admin || seen[0].System {
		t.Errorf("impersonating: peer %+v, want %s and no administrator", seen[0], sid)
	}
	if seen[1].SID != sid || !seen[1].Admin {
		t.Errorf("as itself: peer %+v, want %s, administrator", seen[1], sid)
	}
}

// A client that dials at SECURITY_ANONYMOUS, as noctis did before the service
// read the connection's token, is refused and told to update.
func TestPipeRefusesAnAnonymousClient(t *testing.T) {
	trustOwnProcess(t)
	authorized := false
	path := listenTest(t, nil, func(Peer) error { authorized = true; return nil })
	sock, _ := dialRaw(t, path) // go-winio's default level: anonymous
	_, err := NewClient(sock).Status()
	var perr *Error
	if !errors.As(err, &perr) || perr.Code != CodeDenied || !strings.Contains(perr.Message, "update noctis") {
		t.Fatalf("an anonymous client got %v", err)
	}
	if authorized {
		t.Fatal("an anonymous client reached the authorizer")
	}
}
