//go:build unix

package privileged

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// socketDir is a short-named temporary directory. A unix socket path is capped
// at around a hundred bytes, and a directory named after the test overruns it,
// so the sockets live under a two-letter prefix instead.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "nb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestDefaultEndpoint(t *testing.T) {
	for goos, want := range map[string]string{
		"darwin":  "/var/run/noctis/broker.sock",
		"linux":   "/run/noctis/broker.sock",
		"windows": `\\.\pipe\noctis-broker`,
		"plan9":   "",
	} {
		if got := DefaultEndpoint(goos); got != want {
			t.Errorf("DefaultEndpoint(%q) = %q, want %q", goos, got, want)
		}
	}
	// The endpoint for this machine is a system path, never one under the
	// user's own directories — a user-writable path could not carry the trust.
	if p := DefaultEndpoint(runtime.GOOS); p != "" && !filepath.IsAbs(p) {
		t.Errorf("this machine's endpoint is not absolute: %q", p)
	}
}

func TestCheckEndpoint(t *testing.T) {
	root := EndpointInfo{Socket: true, OwnerUID: 0, DirOwnerUID: 0, DirMode: fs.ModeDir | 0o755}
	if err := CheckEndpoint(root); err != nil {
		t.Errorf("a root-owned socket in a root-owned directory was refused: %v", err)
	}
	for name, info := range map[string]EndpointInfo{
		"not a socket":     {Socket: false, DirMode: fs.ModeDir | 0o755},
		"user's socket":    {Socket: true, OwnerUID: 501, DirOwnerUID: 0, DirMode: fs.ModeDir | 0o755},
		"user's directory": {Socket: true, OwnerUID: 0, DirOwnerUID: 501, DirMode: fs.ModeDir | 0o755},
		"unknown owner":    {Socket: true, OwnerUID: -1, DirOwnerUID: 0, DirMode: fs.ModeDir | 0o755},
		"group-writable":   {Socket: true, OwnerUID: 0, DirOwnerUID: 0, DirMode: fs.ModeDir | 0o775},
		"world-writable":   {Socket: true, OwnerUID: 0, DirOwnerUID: 0, DirMode: fs.ModeDir | 0o777},
	} {
		if err := CheckEndpoint(info); !errors.Is(err, ErrUntrusted) {
			t.Errorf("%s was not refused as untrusted: %v", name, err)
		}
	}
}

func TestStatEndpoint(t *testing.T) {
	dir := socketDir(t)
	// Nothing there: not installed.
	if _, err := StatEndpoint(filepath.Join(dir, "absent.sock")); !errors.Is(err, ErrNoBroker) {
		t.Errorf("a missing endpoint was not ErrNoBroker: %v", err)
	}
	// A regular file is not a socket, and the check says so.
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := StatEndpoint(plain)
	if err != nil {
		t.Fatal(err)
	}
	if info.Socket {
		t.Error("a regular file read as a socket")
	}
	// A real socket, ours: read back as a socket owned by this user, which the
	// trust check refuses — there is no user-run broker.
	path := filepath.Join(dir, "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	info, err = StatEndpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Socket || info.OwnerUID != os.Getuid() {
		t.Errorf("socket stat = %+v", info)
	}
	if err := CheckEndpoint(info); !errors.Is(err, ErrUntrusted) {
		t.Errorf("a user-owned socket was trusted: %v", err)
	}
}

// A path that cannot be reached at all — not merely absent — surfaces as
// itself, so a permission problem is not reported as "not installed".
func TestStatEndpointUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads through a 0000 directory")
	}
	dir := t.TempDir()
	closed := filepath.Join(dir, "closed")
	if err := os.Mkdir(closed, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	_, err := StatEndpoint(filepath.Join(closed, "broker.sock"))
	if err == nil || errors.Is(err, ErrNoBroker) {
		t.Errorf("an unreadable endpoint read as absent: %v", err)
	}
}

func TestDialRefusesUntrustedAndAbsent(t *testing.T) {
	dir := socketDir(t)
	// Absent: not installed.
	if _, err := Dial(filepath.Join(dir, "absent.sock")); !errors.Is(err, ErrNoBroker) {
		t.Errorf("dialling nothing: %v", err)
	}
	// Listening, but as this user: refused before a byte is sent. This is the
	// trust model's point — a user-run broker is never spoken to.
	path := filepath.Join(dir, "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go ServeListener(l, nil, nil)
	if _, err := Dial(path); !errors.Is(err, ErrUntrusted) {
		t.Errorf("dialling a user-run broker: %v", err)
	}
}

// The whole transport over a real socket: the service accepts, authenticates the
// peer by its kernel-supplied uid, and serves the protocol.
func TestServeListenerOverASocket(t *testing.T) {
	path := filepath.Join(socketDir(t), "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go ServeListener(l, nil, OwnerOnly(os.Getuid()))

	// The trust check is what refuses a user-owned socket, so the test connects
	// past it; what is under test here is the service side.
	sock, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	// A nil Effects is the Unsupported one, so the lease and Status answer and a
	// mutation is refused as unsupported — all three prove the connection
	// carries the protocol.
	cl := NewClient(sock)
	if _, err := cl.Status(); err != nil {
		t.Errorf("status over the socket: %v", err)
	}
	if err := cl.AcquireScope("m", ScopeSpec{Kind: "proxy"}); err != nil {
		t.Fatalf("acquire over the socket: %v", err)
	}
	var perr *Error
	err = cl.ApplyProxy("m", ProxySpec{HTTPHost: "127.0.0.1", HTTPPort: 1081})
	if !errors.As(err, &perr) || perr.Code != CodeUnsupported {
		t.Errorf("apply over the socket: %v", err)
	}
}

// A peer the authorizer rejects gets a denied answer and the connection closed;
// it never reaches the effects.
func TestServeListenerDeniesForeignPeer(t *testing.T) {
	path := filepath.Join(socketDir(t), "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go ServeListener(l, nil, OwnerOnly(os.Getuid()+1))

	sock, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	// The client returns the refusal itself, so a diagnostic can tell "you are
	// not an owner" from a broken connection.
	var perr *Error
	if _, err := NewClient(sock).Status(); !errors.As(err, &perr) || perr.Code != CodeDenied {
		t.Errorf("a refused peer got %v", err)
	}
}

func TestOwnerOnly(t *testing.T) {
	auth := OwnerOnly(501)
	if err := auth(Peer{UID: 0}); err != nil {
		t.Errorf("root was refused: %v", err)
	}
	if err := auth(Peer{UID: 501}); err != nil {
		t.Errorf("the owner was refused: %v", err)
	}
	if err := auth(Peer{UID: 502}); err == nil {
		t.Error("another user was authorized")
	}
}

// peerUID answers only for a unix socket; anything else cannot be authenticated,
// and serveOne turns that into a denial rather than serving blind.
func TestPeerUIDNeedsAUnixSocket(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, err := peerUID(a); err == nil {
		t.Error("a pipe reported a peer uid")
	}
	go serveOne(NewBroker(nil), b, nil)
	var resp Response
	if err := readFrame(a, &resp); err != nil {
		t.Fatalf("no refusal frame: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != CodeDenied {
		t.Errorf("unauthenticated peer = %+v", resp)
	}
}

// Listen makes the directory it binds in, removes a socket a killed service
// left behind, and reports a path it cannot bind rather than pretending to
// listen.
func TestListenStaleAndUnbindable(t *testing.T) {
	dir := socketDir(t)
	// A directory that is not there yet is made, because launchd has no way to
	// make it and a first start would otherwise have nowhere to bind.
	fresh := filepath.Join(dir, "run", "noctis")
	l0, err := Listen(filepath.Join(fresh, "broker.sock"))
	if err != nil {
		t.Fatalf("a missing directory was not made: %v", err)
	}
	_ = l0.Close()
	if fi, err := os.Stat(fresh); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("the directory it made = %v (%v)", fi, err)
	}

	path := filepath.Join(dir, "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	// Leave the socket file behind, the way a killed process would.
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("the stale socket was not left behind: %v", err)
	}
	l2, err := Listen(path)
	if err != nil {
		t.Fatalf("a stale socket was not cleared: %v", err)
	}
	_ = l2.Close()

	// A path whose parent is a file is not a directory it can make, and says so.
	blocked := filepath.Join(dir, "a-file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(filepath.Join(blocked, "broker.sock")); err == nil {
		t.Error("binding under a file succeeded")
	}
}

// With the ownership seam describing a root-owned endpoint, a dial goes through
// and the returned connection carries the protocol and closes cleanly.
func TestDialTrustedEndpoint(t *testing.T) {
	path := filepath.Join(socketDir(t), "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go ServeListener(l, nil, OwnerOnly(os.Getuid()))

	real := statEndpoint
	statEndpoint = func(p string) (EndpointInfo, error) {
		info, err := real(p)
		if err != nil {
			return info, err
		}
		info.OwnerUID, info.DirOwnerUID, info.DirMode = 0, 0, fs.ModeDir|0o755
		return info, nil
	}
	t.Cleanup(func() { statEndpoint = real })

	conn, err := Dial(path)
	if err != nil {
		t.Fatalf("dialling a trusted endpoint: %v", err)
	}
	if _, err := conn.Status(); err != nil {
		t.Errorf("status over a dialled connection: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	// A trusted endpoint with nothing listening is still no broker.
	_ = l.Close()
	if _, err := Dial(path); !errors.Is(err, ErrNoBroker) {
		t.Errorf("dialling a dead endpoint: %v", err)
	}
}

// A scope is one machine-wide resource: a second owner asking for it is refused
// while the first holds it, and gets it once the first connection ends.
func TestScopeIsHeldByOneOwner(t *testing.T) {
	path := filepath.Join(socketDir(t), "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	eff := &leaseEffects{}
	go ServeListener(l, eff, OwnerOnly(os.Getuid()))

	first, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewClient(first).AcquireScope("m", ScopeSpec{Kind: "proxy"}); err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	// Re-acquiring one's own lease is idempotent.
	if err := NewClient(first).AcquireScope("m", ScopeSpec{Kind: "proxy"}); err != nil {
		t.Errorf("re-acquire by the holder: %v", err)
	}

	second, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	secondClient := NewClient(second)
	if err := secondClient.AcquireScope("m", ScopeSpec{Kind: "proxy"}); code(err) != CodeScopeHeld {
		t.Errorf("a second owner took a held scope: %v", err)
	}
	// It cannot mutate under a lease it does not hold, either.
	if err := secondClient.ApplyProxy("m", ProxySpec{HTTPHost: "127.0.0.1", HTTPPort: 1081}); code(err) != CodeNoScope {
		t.Errorf("a mutation without a lease: %v", err)
	}
	// Nor release someone else's.
	if err := secondClient.ReleaseScope("m"); code(err) != CodeScopeHeld {
		t.Errorf("a second owner released a held scope: %v", err)
	}

	// The first connection going takes its lease with it, and the machine work
	// is given back — that is the "client went away" path (§4.5).
	_ = first.Close()
	waitFor(t, func() bool { return eff.released() == 1 })
	if err := secondClient.AcquireScope("m", ScopeSpec{Kind: "proxy"}); err != nil {
		t.Errorf("the scope was not freed when its owner went: %v", err)
	}
}

// Request ids are each client's own counter, so two owners both open with "r1".
// The idempotency cache must not hand the second one the first's answer.
func TestIdempotencyIsPerOwner(t *testing.T) {
	path := filepath.Join(socketDir(t), "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	eff := &leaseEffects{}
	go ServeListener(l, eff, OwnerOnly(os.Getuid()))

	spec := ProxySpec{HTTPHost: "127.0.0.1", HTTPPort: 1081}
	for i := 0; i < 2; i++ {
		sock, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		cl := NewClient(sock)
		if err := cl.AcquireScope("m", ScopeSpec{Kind: "proxy"}); err != nil {
			t.Fatalf("owner %d acquire: %v", i, err)
		}
		// Both owners send this as request "r2", the first id after the lease.
		if err := cl.ApplyProxy("m", spec); err != nil {
			t.Fatalf("owner %d apply: %v", i, err)
		}
		_ = sock.Close()
		waitFor(t, func() bool { return eff.released() == i+1 })
	}
	if got := eff.applies(); got != 2 {
		t.Errorf("apply ran %d times for two owners, want 2 — one was served from the other's cache", got)
	}
}

// waitFor polls a condition that a server goroutine settles, so a disconnect's
// cleanup is awaited rather than assumed.
func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the broker did not settle in time")
}

// leaseEffects counts what the broker asked of the machine.
type leaseEffects struct {
	Unsupported
	mu      sync.Mutex
	applied int
	freed   int
}

func (e *leaseEffects) ApplyProxy(string, ProxySpec) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.applied++
	return nil
}

func (e *leaseEffects) ReleaseScope(string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.freed++
	return nil
}

func (e *leaseEffects) applies() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.applied
}

func (e *leaseEffects) released() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.freed
}

func TestSystemStateDir(t *testing.T) {
	if got := SystemStateDir("darwin", os.Getenv); got != "/Library/Application Support/Noctis" {
		t.Errorf("darwin = %q", got)
	}
	if got := SystemStateDir("linux", os.Getenv); got != "/var/lib/noctis" {
		t.Errorf("linux = %q", got)
	}
	env := func(k string) string {
		if k == "ProgramData" {
			return `D:\Data`
		}
		return ""
	}
	if got := SystemStateDir("windows", env); got != `D:\Data\Noctis` {
		t.Errorf("windows = %q", got)
	}
	if got := SystemStateDir("windows", func(string) string { return "" }); got != `C:\ProgramData\Noctis` {
		t.Errorf("windows fallback = %q", got)
	}
	if got := SystemStateDir("plan9", os.Getenv); got != "" {
		t.Errorf("unknown platform = %q", got)
	}
}

// The journal directory is a privilege boundary: what it holds is what a
// recovery writes into the machine, so anything a user could write into is
// refused.
func TestCheckStateDir(t *testing.T) {
	if err := CheckStateDir(StateInfo{Dir: true, OwnerUID: 0, Mode: fs.ModeDir | 0o700}); err != nil {
		t.Errorf("a root-owned private directory was refused: %v", err)
	}
	for name, info := range map[string]StateInfo{
		"not a directory": {Dir: false, Mode: 0o600},
		"user's":          {Dir: true, OwnerUID: 501, Mode: fs.ModeDir | 0o700},
		"unknown owner":   {Dir: true, OwnerUID: -1, Mode: fs.ModeDir | 0o700},
		"group-writable":  {Dir: true, OwnerUID: 0, Mode: fs.ModeDir | 0o770},
		"world-writable":  {Dir: true, OwnerUID: 0, Mode: fs.ModeDir | 0o777},
	} {
		if err := CheckStateDir(info); !errors.Is(err, ErrUnsafeState) {
			t.Errorf("%s was not refused: %v", name, err)
		}
	}
}

func TestStatStateDir(t *testing.T) {
	dir := t.TempDir()
	// A directory the installer has not made says so, rather than being unsafe.
	_, err := StatStateDir(filepath.Join(dir, "absent"))
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("a missing state directory: %v", err)
	}
	// This user's own directory reads back as theirs, which the check refuses.
	info, err := StatStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Dir || info.OwnerUID != os.Getuid() {
		t.Errorf("state stat = %+v", info)
	}
	if err := CheckStateDir(info); !errors.Is(err, ErrUnsafeState) {
		t.Errorf("a user-owned state directory was trusted: %v", err)
	}
	// A path that cannot be read at all surfaces as itself.
	if os.Getuid() == 0 {
		return
	}
	closed := filepath.Join(dir, "closed")
	if err := os.Mkdir(closed, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	if _, err := StatStateDir(filepath.Join(closed, "inner")); err == nil || strings.Contains(err.Error(), "does not exist") {
		t.Errorf("an unreadable state path read as absent: %v", err)
	}
}

// The gateway is the capture's, not the scope holder's: any authorised owner
// reads it, lease or no lease, because a browser session that never asked for
// the TUN still has to dial through it.
func TestTUNGatewayAnyOwner(t *testing.T) {
	path := filepath.Join(socketDir(t), "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	eff := &fakeEffects{tun: TUNInfo{Phase: PhaseOff}}
	go ServeListener(l, eff, OwnerOnly(os.Getuid()))

	a, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ownerA, ownerB := NewClient(a), NewClient(b)

	// With no capture up there is no gateway to hand out.
	if _, err := ownerB.TUNGateway(); code(err) != CodeNoTUN {
		t.Errorf("gateway with no tun: %v", err)
	}
	if err := ownerA.AcquireScope("machine/tun", ScopeSpec{Kind: "tun"}); err != nil {
		t.Fatal(err)
	}
	ownerA.SetSession("session-a")
	eff.mu.Lock()
	eff.tun = activeTUN
	eff.mu.Unlock()
	if _, err := ownerA.StartTUN("machine/tun", validTUN); err != nil {
		t.Fatalf("A start: %v", err)
	}
	// B holds no scope and still reads A's gateway.
	info, err := ownerB.TUNGateway()
	if err != nil {
		t.Fatalf("B gateway: %v", err)
	}
	if info.Gateway != activeTUN.Gateway || info.Phase != PhaseActive {
		t.Errorf("B read %+v", info)
	}
	// B cannot mutate the capture for all that.
	if err := ownerB.StopTUN("machine/tun"); code(err) != CodeNoScope {
		t.Errorf("B stopped A's tun: %v", err)
	}
}

// A long-poll holds only its own connection: the broker serves each connection
// on its own goroutine and the watch takes no broker lock, so another owner's
// requests go through while it waits.
func TestTUNWatchDoesNotBlockOtherOwners(t *testing.T) {
	path := filepath.Join(socketDir(t), "broker.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	eff := &fakeEffects{tun: activeTUN}
	go ServeListener(l, eff, OwnerOnly(os.Getuid()))

	watcher, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	other, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()

	woke := make(chan TUNInfo, 1)
	go func() {
		info, _ := NewClient(watcher).WatchTUN(1, 10*time.Second)
		woke <- info
	}()
	time.Sleep(20 * time.Millisecond) // let the watch reach the broker
	oc := NewClient(other)
	done := make(chan error, 1)
	go func() {
		_, err := oc.TUNGateway()
		if err == nil {
			_, err = oc.Status()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the other owner's reads: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a watch on one connection held up another")
	}
	eff.bump()
	select {
	case info := <-woke:
		if info.Gen != 2 {
			t.Errorf("woken watch = %+v", info)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watch did not wake on the change")
	}
}

// A socket path the kernel will not bind (longer than sun_path) is an error,
// not a listener that never answers.
func TestListenRefusesAPathTheKernelCannotBind(t *testing.T) {
	dir := socketDir(t)
	if l, err := Listen(filepath.Join(dir, strings.Repeat("a", 200)+".sock")); err == nil {
		_ = l.Close()
		t.Fatal("a path longer than a socket address was bound")
	}
}
