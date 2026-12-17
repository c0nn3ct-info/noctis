package app

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"noctis/internal/compile"
	"noctis/internal/domain"
	"noctis/internal/observe"
	"noctis/internal/privileged"
	"noctis/internal/store"
)

// Mode 3 (TUN) wiring (§4.4). The capture is the privileged component's: its
// core owns the interface and hands the machine's traffic to this session's
// core on a credentialed loopback upstream, and this session's core leaves the
// machine only through the component's gateway. What this file adds is how the
// session asks for that — never by doing the work itself.
//
// The division is the trust model's (§4.5): raising the device, the routes, the
// DNS interception and the independent fail-closed filter (gate G14) all need
// elevation, so they are the broker's, and the session only asks. A machine
// with no installed component has nothing to ask, which is what keeps mode 3
// refused here — and the refusal now names the endpoint and why it was not
// trusted, instead of being a constant.

// ErrTUNUnavailable is a fail-closed refusal of mode 3: the core is not
// TUN-qualified, or the privileged component that raises the interface is not
// installed, not trustworthy, or unwilling. Nothing on the machine is touched
// when it is returned.
var ErrTUNUnavailable = errors.New("tun is unavailable")

// tunScope is the lease a TUN session holds. The interface and its routes are
// machine-wide, not per-user, so there is one scope and a second session asking
// for it is refused by the broker rather than queued.
const tunScope = "machine/tun"

// BrokerConn is what a session needs of a connection to the privileged
// component. It is an interface, not the concrete client, so a test can run a
// real broker over a socket it is allowed to create.
type BrokerConn interface {
	AcquireScope(scope string, spec privileged.ScopeSpec) error
	ReleaseScope(scope string) error
	// SetSession names the session the requests are for; the broker files a
	// capture under it.
	SetSession(id string)
	// StartTUN raises the capture and reads back its interface and the
	// gateway the session's core dials out through.
	StartTUN(scope string, spec privileged.TUNSpec) (privileged.TUNInfo, error)
	StopTUN(scope string) error
	// TUNGateway reads the capture's state, phase included; WatchTUN waits for
	// it to change. Both need no lease. A watch holds its connection for the
	// whole wait, so it is given one of its own.
	TUNGateway() (privileged.TUNInfo, error)
	WatchTUN(sinceGen uint64, wait time.Duration) (privileged.TUNInfo, error)
	// Recover asks the component to put back whatever a gone owner left it
	// holding, and says what it did. Its journals are in the service's own
	// protected state, so this is the only way to reach them.
	Recover() (privileged.RecoveryReport, error)
	Close() error
}

// BrokerLink is how the app finds and reaches the privileged component.
type BrokerLink interface {
	// Endpoint is where the component is expected on this platform, or "" where
	// none is defined. It is a system path, so it names no user.
	Endpoint() string
	// Trusted reports whether an installed component is listening and is the
	// machine's own, with a reason when it is not. It opens no connection, so
	// the interface can ask on every draw.
	Trusted() (bool, string)
	// Dial connects to it. A caller that has not asked Trusted first still gets
	// the ownership check — Dial repeats it before it sends a byte.
	Dial() (BrokerConn, error)
}

// systemBroker is the real link: the OS's own endpoint for this platform.
type systemBroker struct{ path string }

func (b systemBroker) Endpoint() string { return b.path }

func (b systemBroker) Trusted() (bool, string) {
	if b.path == "" {
		return false, "no privileged component is defined for " + runtime.GOOS + " yet; use mode 0 or 2"
	}
	info, err := privileged.StatEndpoint(b.path)
	if err != nil {
		return false, err.Error()
	}
	if err := privileged.CheckEndpoint(info); err != nil {
		return false, err.Error()
	}
	return true, ""
}

func (b systemBroker) Dial() (BrokerConn, error) { return privileged.Dial(b.path) }

// brokerLink is the link this App uses: the injected one, or this machine's.
func (a *App) brokerLink() BrokerLink {
	if a.Broker != nil {
		return a.Broker
	}
	return systemBroker{path: privileged.DefaultEndpoint(runtime.GOOS)}
}

// modeThreeGOOS is the OS mode 3 is judged for; a variable so tests can ask about another.
var modeThreeGOOS = runtime.GOOS

// ModeThreeSupported reports whether this build can run mode 3 on goos.
// macOS, Linux and Windows have a privileged component; every other OS is
// refused.
func ModeThreeSupported(goos string) bool {
	return goos == "darwin" || goos == "linux" || goos == "windows"
}

// tunUnavailable reports why mode 3 cannot run, or "" when it can. sing-box is
// the only TUN-qualified core in v1 (xray is not qualified, mihomo has its own
// matrix, §4.4); even then the privileged component must be there to raise the
// interface and hold the fail-closed filter.
func (a *App) tunUnavailable(coreID domain.Core) string {
	// First, so no OS where the component cannot exist is sent to install it.
	if !ModeThreeSupported(modeThreeGOOS) {
		return "mode 3 is not supported on " + modeThreeGOOS
	}
	if coreID != domain.CoreSingBox {
		return "TUN is not qualified for " + string(coreID) + " in this version; use mode 0 or 2"
	}
	return a.brokerReason()
}

// brokerReason is why the component cannot be used, with the command that
// installs it, or "" when it can.
func (a *App) brokerReason() string {
	link := a.brokerLink()
	_, reason := link.Trusted()
	if reason != "" && link.Endpoint() != "" && ModeThreeSupported(modeThreeGOOS) {
		reason += `; run "noctis service install"`
	}
	return reason
}

// modeThreeRefusal is every reason mode 3 cannot start that is known before the
// broker is asked: an unqualified core or no trusted component, a sing-box too
// old for the gateway schema, and listener ports — the core's only inbound is
// the capture's upstream, so a port asked for could not be honoured.
func modeThreeRefusal(a *App, s *domain.Server, coreID domain.Core, version string, in UpInput) error {
	// The system-mode install copies only the sing-box binary into its secured,
	// digest-checked directory. A library loaded by that privileged process
	// would sit outside the check, so the install is not extended for cronet,
	// and a naive server has nothing to run on in mode 3 until the owner
	// decides how the library is covered.
	if s.Protocol == domain.Naive {
		return ErrNaiveSystemMode
	}
	if reason := a.tunUnavailable(coreID); reason != "" {
		return fmt.Errorf("%w: %s", ErrTUNUnavailable, reason)
	}
	if reason := legacyBrowser(observe.Open(a.Dirs.Run)); reason != "" {
		return fmt.Errorf("%w: %s", ErrTUNUnavailable, reason)
	}
	if major, minor, _ := domain.Semver2(version); major < 1 || (major == 1 && minor < 12) {
		return fmt.Errorf("%w: mode 3 needs sing-box 1.12 or newer, this is %s", compile.ErrUnsupported, version)
	}
	if in.Port != 0 || in.HTTPPort != 0 {
		return fmt.Errorf("%w: mode 3 opens no listener for apps, so --port and --http-port do not apply", ErrBadValue)
	}
	return nil
}

// legacyBrowser names a browser helper that would break under mode 3, or ""
// when there is none (§4, "Legacy"). A helper that follows mode 3 says so in
// its registry record (TUNAware); one that does not keeps binding its core to
// the physical adapter, which the broker's filter blocks, and the browser
// stops working with nothing anywhere saying why. Only a live owner counts: a
// helper that crashed leaves its record behind, and the registry's own
// liveness check (Entry.Alive, the owner's pid) is what tells the two apart.
//
// What this cannot see: a helper older than the registry record writes none
// at all, so a browser running one looks exactly like no browser. There is no
// other trace of it to look for, and none is invented here.
//
// A registry that cannot be read is no evidence either way. It is discovery,
// not a lock; the session that follows publishes into it and says what is
// wrong if it cannot.
func legacyBrowser(reg *observe.Registry) string {
	listing, err := reg.List()
	if err != nil {
		return ""
	}
	for _, e := range listing.Entries {
		if e.Alive && e.Record.Surface == observe.SurfaceBrowser && !e.Record.TUNAware {
			return "the browser helper is too old for mode 3; update the noctis extension's helper"
		}
	}
	return ""
}

// TUNSupported reports whether mode 3 can run on this machine, with a reason
// when it cannot, for the interface to decide whether to offer the mode. It
// gates on the privileged component alone; whether a given server's core is
// TUN-qualified is checked per-connect (tunUnavailable).
func (a *App) TUNSupported() (bool, string) {
	if !ModeThreeSupported(modeThreeGOOS) {
		return false, "mode 3 is not supported on " + modeThreeGOOS
	}
	ok, _ := a.brokerLink().Trusted()
	return ok, a.brokerReason()
}

// PrivilegedStatus is what the machine's privileged component looks like from
// here: where it belongs, whether it is there, and whether it is the machine's
// own. Read-only, and it opens no connection — a diagnostic must not be the
// thing that wakes a service.
type PrivilegedStatus struct {
	// Endpoint is the platform's path for the installed service, or "" where no
	// form of it is defined yet.
	Endpoint string `json:"endpoint,omitempty"`
	// Installed is whether a component is listening there and is trustworthy.
	// Both halves matter: a socket a user could have planted is not installed
	// as far as anything here is concerned.
	Installed bool `json:"installed"`
	// Reason says why not, in the same words the mode-3 refusal uses.
	Reason string `json:"reason,omitempty"`
	// Service is the installed service's state, which says what to do next.
	Service ServiceStatus `json:"service"`
	// StrandedCapture is set by the diagnostic when the component's journal says
	// a capture exists and the component does not answer: its filter may still
	// hold the machine's network, and the one way out that needs nothing running
	// is the manual command design §5 gives (pfctl, nft, or on Windows the
	// installed broker's unblock).
	StrandedCapture bool `json:"strandedCapture,omitempty"`
	// UnsupportedOS names the OS when mode 3 does not exist there at all; empty
	// means supported, so a zero PrivilegedStatus keeps its old meaning.
	UnsupportedOS string `json:"unsupportedOS,omitempty"`
}

// captureJournal reports whether the component's capture journal exists. A
// seam for the tests.
var captureJournal = func() bool { return journalPresent(runtime.GOOS, os.Getenv, os.Stat) }

// journalPresent is whether goos's state directory shows a capture journal to
// this user. Only a stat that succeeds counts: a refused one is no evidence.
// On unix the directory is root's alone and refuses everyone, whether the file
// is there or not; on Windows %ProgramData%\Noctis is SYSTEM's and the
// Administrators' alone, so it answers an elevated administrator — the one who
// can run the way out — and refuses an ordinary user, as on unix.
func journalPresent(goos string, getenv func(string) string, stat func(string) (os.FileInfo, error)) bool {
	dir := privileged.SystemStateDir(goos, getenv)
	if dir == "" {
		return false
	}
	// The Windows directory is a Windows path whatever host reads the rule.
	path := filepath.Join(dir, "tun.json")
	if goos == "windows" {
		path = dir + `\tun.json`
	}
	_, err := stat(path)
	return err == nil
}

// socketLeftBehind reports whether the component's socket is still there. A
// broker that exits cleanly removes it, so one that is there with nobody behind
// it is a crash's: the state directory is private to root (the journal above is
// invisible to a user in practice, measured in Task 13's fix round), and this is
// the trace of a dead component an ordinary user can see. A seam for the tests.
var socketLeftBehind = func() bool { return socketTrace(runtime.GOOS, os.Lstat) }

// socketTrace is socketLeftBehind for goos. A Windows named pipe goes with the
// last handle to it, so a dead broker leaves none, and the pipe is not even
// looked at: a stat would open it, as a client.
func socketTrace(goos string, lstat func(string) (os.FileInfo, error)) bool {
	if goos == "windows" {
		return false
	}
	path := privileged.DefaultEndpoint(goos)
	if path == "" {
		return false
	}
	fi, err := lstat(path)
	return err == nil && fi.Mode()&os.ModeSocket != 0
}

// strandedCapture is whether the component may have left a capture holding the
// machine: its journal exists, or its socket was left behind, and it does not
// answer. It connects only then, so a machine with no such trace never has a
// service woken by a diagnostic.
func (a *App) strandedCapture() bool {
	if !captureJournal() && !socketLeftBehind() {
		return false
	}
	conn, err := a.brokerLink().Dial()
	if err != nil {
		return true
	}
	_ = conn.Close()
	return false
}

// PrivilegedComponent reports the component's state for a diagnostic.
func (a *App) PrivilegedComponent() PrivilegedStatus {
	link := a.brokerLink()
	ok, reason := link.Trusted()
	svc := a.ServiceStatus()
	// The receipt stays out: this status goes into reports, and the owners'
	// uids and install paths are not what a report is for.
	svc.Receipt = nil
	st := PrivilegedStatus{Endpoint: link.Endpoint(), Installed: ok, Reason: reason, Service: svc}
	if !ModeThreeSupported(modeThreeGOOS) {
		st.UnsupportedOS = modeThreeGOOS
	}
	return st
}

// The capture interface mode 3 asks the broker for: a fixed private subnet
// chosen not to overlap common LAN, VPN or Docker ranges (§4.4). The broker
// refuses any other values, and decides the route flags for itself.
const (
	tunInet4 = "172.19.0.1/30"
	tunInet6 = "fdfe:dcba:9876::1/126"
	tunMTU   = 9000
)

// tunSpec is the capture, said to the broker: the interface, the capture policy
// the preferences hold, and the session's upstream — the loopback mixed inbound
// the capture hands the machine's traffic to, on a free port and behind fresh
// random credentials so no other local process can use it. The v6 address is
// sent whenever IPv6 is proxied, since the broker will not proxy it without
// one, and dropped when IPv6 is blocked.
func tunSpec(policy store.TUNPolicy) (privileged.TUNSpec, error) {
	port, err := freePort()
	if err != nil {
		return privileged.TUNSpec{}, err
	}
	spec := privileged.TUNSpec{
		Inet4: tunInet4, Inet6: tunInet6, MTU: tunMTU, Stack: privileged.CaptureStack(modeThreeGOOS), AutoRoute: true,
		IPv6Policy: orDefaultStr(policy.IPv6Policy, "proxy"),
		LANPolicy:  orDefaultStr(policy.LANPolicy, "respect-rules"),
		Upstream:   privileged.Upstream{Port: port, User: credential(), Pass: credential()},
		// The resolver the capture sends the queries it cannot answer itself
		// to, through the upstream; the same one the compiled configs use.
		DNS: compile.DefaultDNSDirect,
	}
	// A machine with IPv6 switched off cannot give the capture's interface a v6
	// address; proxying IPv6 there would only fail the start. Blocking it is
	// what that machine has anyway, and the filter keeps v6 closed.
	if spec.IPv6Policy == "proxy" && ipv6Off() {
		spec.IPv6Policy = "block"
	}
	if spec.IPv6Policy == "block" {
		spec.Inet6 = ""
	}
	return spec, nil
}

// credentialLen is the length of an upstream's user and password: inside the
// broker's 16–64 rule, and about 190 bits each.
const credentialLen = 32

// credential is a fresh random secret of credentialLen letters and digits. A
// byte is kept only below the largest multiple of the alphabet, so every
// character is equally likely; crypto/rand.Read always fills its buffer and
// never fails, so there is no error to hand back.
func credential() string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	const limit = 256 - 256%len(alphabet)
	out := make([]byte, 0, credentialLen)
	var buf [credentialLen]byte
	for len(out) < credentialLen {
		_, _ = rand.Read(buf[:])
		for _, c := range buf {
			if int(c) < limit && len(out) < credentialLen {
				out = append(out, alphabet[int(c)%len(alphabet)])
			}
		}
	}
	return string(out)
}

// tunLease is a mode-3 session's hold on the privileged component: the
// connection, the machine scope the interface is up under, the spec the capture
// was raised with (its upstream among it: where the capture hands traffic to),
// and what the broker answered — among it the gateway the session's core must
// leave through. A retry asks for the same spec again, since the core still
// listens on that upstream.
//
// mu guards conn, which a reconnect swaps for a fresh one after the broker
// restarted (tunctl.go); info, which a retry or a reconnect replaces; and
// stopped, which a Restore sets once the broker has taken the capture down, so
// the release that follows does not ask a second time. watch is the session's
// watcher (tunwatch.go), set once before the session is published.
type tunLease struct {
	conn     BrokerConn
	scope    string
	upstream privileged.Upstream
	spec     privileged.TUNSpec
	watch    *tunWatcher

	mu      sync.Mutex
	info    privileged.TUNInfo
	stopped bool
}

// upstreamEndpoint is the session core's only inbound in mode 3: mixed on the
// loopback port the capture was told about, accepting only the credentials it
// was given (§2).
func (t *tunLease) upstreamEndpoint() compile.Endpoint {
	return compile.Endpoint{
		Tag: "upstream-in", Kind: compile.EndpointMixed, Listen: compile.DefaultListen, Port: t.upstream.Port,
		Users: []compile.User{{Username: t.upstream.User, Password: t.upstream.Pass}},
	}
}

// gateway is what the session's core dials out through: the broker's own
// loopback SOCKS, from its answer. nil outside mode 3.
func (t *tunLease) gateway() *compile.Gateway {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	gw := t.info.Gateway
	t.mu.Unlock()
	return &compile.Gateway{Port: gw.Port, User: gw.User, Pass: gw.Pass}
}

// release takes the interface down and gives the scope back, in that order, and
// closes the connection. Every step is attempted even if an earlier one fails:
// the broker's own recovery is what covers a connection that dies mid-teardown,
// and there is nothing better to do with the error here than let it go. It is
// for a lease no session has taken yet; a session's own goes through
// App.releaseLease, which also covers a connection that has failed.
func (t *tunLease) release() {
	if t == nil {
		return
	}
	t.mu.Lock()
	stopped, conn := t.stopped, t.conn
	t.mu.Unlock()
	if !stopped {
		_ = conn.StopTUN(t.scope)
	}
	_ = conn.ReleaseScope(t.scope)
	_ = conn.Close()
}

// releaseLease is a session's end in mode 3: the capture taken down — unless a
// Restore already did — the scope given back, the connection closed. A lease
// connection that has failed gets the stop asked on a fresh one (stopFresh),
// so a session that ends after a broker restart puts the network back at
// once rather than leaving it blocked until the broker's grace runs out; a
// broker that holds no capture for the session has already restored. What the
// stop came to is returned, for whoever must say so.
func (a *App) releaseLease(session string, t *tunLease) error {
	t.mu.Lock()
	stopped, conn := t.stopped, t.conn
	t.mu.Unlock()
	var err error
	if !stopped {
		err = conn.StopTUN(t.scope)
		if err != nil && transport(err) {
			err = a.stopFresh(session, t, conn)
		}
		if errors.Is(err, errCaptureEnded) {
			err = nil
		}
	}
	_ = conn.ReleaseScope(t.scope)
	_ = conn.Close()
	return tunErr(err)
}

// noteRelease keeps what the last mode-3 release came to (TUNReleased).
func (a *App) noteRelease(err error) {
	a.tunMu.Lock()
	defer a.tunMu.Unlock()
	a.tunReleased, a.tunReleaseErr = true, err
}

// TUNReleased reports whether a mode-3 session of this process has ended, and
// whether the stop its end asked for went through: nil when the network is the
// machine's own again, the broker's refusal or the connection's failure when it
// may not be. An interface that left without a restore of its own — a forced
// quit while blocked — says which it was.
func (a *App) TUNReleased() (bool, error) {
	a.tunMu.Lock()
	defer a.tunMu.Unlock()
	return a.tunReleased, a.tunReleaseErr
}

// raiseTUN asks the privileged component for the interface, before the session
// builds or launches anything. A refusal at any step leaves nothing behind: the
// scope is given back and the connection closed, and the caller gets the
// broker's own reason.
//
// The broker files the capture under session, which must be the id the
// session's registry record carries: the broker's recovery matches a returning
// owner to its capture by it.
//
// A gateway the broker did not fully describe is a refusal too: a core told to
// dial it could reach nothing, behind a filter that blocks everything else.
func (a *App) raiseTUN(policy store.TUNPolicy, session string) (*tunLease, error) {
	spec, err := tunSpec(policy)
	if err != nil {
		return nil, fmt.Errorf("%w: no port for the session's upstream: %s", ErrTUNUnavailable, err)
	}
	conn, err := a.brokerLink().Dial()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrTUNUnavailable, err)
	}
	conn.SetSession(session)
	if err := conn.AcquireScope(tunScope, privileged.ScopeSpec{Kind: "tun"}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %s", ErrTUNUnavailable, err)
	}
	info, err := conn.StartTUN(tunScope, spec)
	if err != nil {
		_ = conn.ReleaseScope(tunScope)
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %s", ErrTUNUnavailable, err)
	}
	lease := &tunLease{conn: conn, scope: tunScope, upstream: spec.Upstream, spec: spec, info: info}
	if err := info.Gateway.Validate(); err != nil {
		lease.release()
		return nil, fmt.Errorf("%w: the broker named no usable gateway: %s", ErrTUNUnavailable, err)
	}
	return lease, nil
}
