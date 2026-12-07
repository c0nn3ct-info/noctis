package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/compile"
	"noctis/internal/domain"
	"noctis/internal/engine"
	"noctis/internal/observe"
	"noctis/internal/privileged"
	"noctis/internal/store"
	"noctis/internal/testcore"
)

// refusingLink is a broker that is not there, with the reason a real one gives.
type refusingLink struct{ reason string }

func (l refusingLink) Endpoint() string          { return "/var/run/noctis/broker.sock" }
func (l refusingLink) Trusted() (bool, string)   { return false, l.reason }
func (l refusingLink) Dial() (BrokerConn, error) { return nil, errors.New(l.reason) }

func TestTUNUnavailableReasons(t *testing.T) {
	a := testApp(t)
	a.Broker = refusingLink{reason: "nothing at /var/run/noctis/broker.sock"}
	if r := a.tunUnavailable(domain.CoreSingBox); !strings.Contains(r, "broker.sock") {
		t.Errorf("sing-box reason = %q", r)
	}
	// An unqualified core is refused before the broker is even consulted.
	if r := a.tunUnavailable(domain.CoreXray); !strings.Contains(r, "not qualified") {
		t.Errorf("xray reason = %q", r)
	}
	if a.tunUnavailable(domain.CoreMihomo) == "" {
		t.Error("mihomo is not TUN-qualified and must report a reason")
	}
}

// This machine has no installed privileged component, so the real link refuses
// and says where it looked.
func TestTUNSupportedOnThisMachine(t *testing.T) {
	a := testApp(t)
	ok, reason := a.TUNSupported()
	if ok || reason == "" {
		t.Errorf("TUNSupported = %v %q, want false with a reason", ok, reason)
	}
}

// A platform with no endpoint form at all says so rather than statting "".
func TestSystemBrokerWithoutAnEndpoint(t *testing.T) {
	ok, reason := systemBroker{}.Trusted()
	if ok || !strings.Contains(reason, "no privileged component is defined") {
		t.Errorf("empty endpoint = %v %q", ok, reason)
	}
}

// The spec the broker is asked for follows the policy. A proxied IPv6 carries
// the v6 address — the broker refuses to proxy v6 without one — and a blocked
// v6 is not asked for at all.
func TestTUNSpecFollowsPolicy(t *testing.T) {
	// A machine with IPv6 switched off downgrades proxy to block
	// (TestTunSpecBlocksIPv6WhereTheMachineHasItOff); this one is about the policy alone.
	old := ipv6Off
	t.Cleanup(func() { ipv6Off = old })
	ipv6Off = func() bool { return false }
	spec, err := tunSpec(store.TUNPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if spec.IPv6Policy != "proxy" || spec.LANPolicy != "respect-rules" || spec.Inet6 != "fdfe:dcba:9876::1/126" || spec.Inet4 != "172.19.0.1/30" {
		t.Errorf("default spec = %+v", spec)
	}
	explicit, _ := tunSpec(store.TUNPolicy{IPv6Policy: "proxy"})
	if explicit.Inet6 != "fdfe:dcba:9876::1/126" {
		t.Errorf("proxied v6 without an address: %+v", explicit)
	}
	if err := spec.Validate(); err != nil {
		t.Errorf("the default spec is not valid: %v", err)
	}
	blocked, err := tunSpec(store.TUNPolicy{IPv6Policy: "block", LANPolicy: "bypass"})
	if err != nil {
		t.Fatal(err)
	}
	if blocked.Inet6 != "" || blocked.LANPolicy != "bypass" {
		t.Errorf("blocked spec = %+v", blocked)
	}
	if err := blocked.Validate(); err != nil {
		t.Errorf("the blocked spec is not valid: %v", err)
	}
}

// The upstream is a free loopback port behind credentials no two specs share,
// each 32 letters and digits.
func TestTUNSpecUpstream(t *testing.T) {
	a, err := tunSpec(store.TUNPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := tunSpec(store.TUNPolicy{})
	up := a.Upstream
	if up.Port < 1 || up.Port > 65535 {
		t.Errorf("upstream port %d", up.Port)
	}
	if err := up.Validate(); err != nil {
		t.Errorf("upstream %+v: %v", up, err)
	}
	for _, s := range []string{up.User, up.Pass} {
		if len(s) != 32 || strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789") != "" {
			t.Errorf("credential %q is not 32 alphanumerics", s)
		}
	}
	if up.User == up.Pass || up.User == b.Upstream.User || up.Pass == b.Upstream.Pass {
		t.Error("credentials repeat across specs")
	}
	if a.DNS != compile.DefaultDNSDirect {
		t.Errorf("dns = %q", a.DNS)
	}
}

// With no port for the upstream there is nothing to hand the capture to, so
// the broker is not even dialled.
func TestUpMode3NoUpstreamPort(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	dialled := false
	a.Broker = trustedLink{dial: func() (BrokerConn, error) { dialled = true; return nil, errors.New("unreached") }}
	old := freePort
	t.Cleanup(func() { freePort = old })
	freePort = func() (int, error) { return 0, errors.New("no ports") }
	if _, err := a.raiseTUN(store.TUNPolicy{}, "s"); !errors.Is(err, ErrTUNUnavailable) || !strings.Contains(err.Error(), "no ports") {
		t.Errorf("raise with no port: %v", err)
	}
	if dialled {
		t.Error("the broker was dialled with no upstream to give it")
	}
}

func TestUpMode3FailsClosedWithoutABroker(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	a.Broker = refusingLink{reason: "nothing is listening"}
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	_, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if !errors.Is(err, ErrTUNUnavailable) {
		t.Fatalf("mode-3 up: err = %v, want ErrTUNUnavailable", err)
	}
	// Fail-closed: nothing was launched, so the registry stays empty.
	l, _ := a.Status()
	if len(l.Entries) != 0 {
		t.Errorf("a refused mode-3 up left a session: %+v", l.Entries)
	}
}

// A broker that is trusted but cannot dial is still a refusal, and the reason
// carries the dial's own words.
func TestUpMode3DialFailure(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	a.Broker = trustedLink{dialErr: errors.New("connection refused")}
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	_, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if !errors.Is(err, ErrTUNUnavailable) || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("mode-3 up over a dead endpoint: %v", err)
	}
}

// trustedLink is a broker the ownership check would accept, over whatever
// connection the test hands it.
type trustedLink struct {
	path    string
	dial    func() (BrokerConn, error)
	dialErr error
}

func (l trustedLink) Endpoint() string        { return l.path }
func (l trustedLink) Trusted() (bool, string) { return true, "" }
func (l trustedLink) Dial() (BrokerConn, error) {
	if l.dialErr != nil {
		return nil, l.dialErr
	}
	return l.dial()
}

// socketConn is a connection to a broker over a real unix socket. The ownership
// check is what refuses a user-owned socket, and it is exercised in the
// privileged package; here the socket is the transport for the session wiring.
type socketConn struct {
	*privileged.Client
	sock net.Conn
}

func (c *socketConn) Close() error { return c.sock.Close() }

// liveBroker runs a real broker over a real socket and hands back a link to it.
func liveBroker(t *testing.T, eff privileged.Effects) trustedLink {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("windows: serves a unix socket; on Windows the broker serves a named pipe, tested in internal/privileged's transport_windows_test.go")
	}
	dir, err := os.MkdirTemp("", "nb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "broker.sock")
	l, err := privileged.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go privileged.ServeListener(l, eff, privileged.OwnerOnly(os.Getuid()))
	return trustedLink{path: path, dial: func() (BrokerConn, error) {
		sock, err := net.Dial("unix", path)
		if err != nil {
			return nil, err
		}
		return &socketConn{Client: privileged.NewClient(sock), sock: sock}, nil
	}}
}

// A broker that is there and leases the scope but cannot raise the interface —
// which is every platform today — refuses the up, and gives the scope back.
func TestUpMode3RefusedByTheBroker(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	eff := &countingEffects{}
	a.Broker = liveBroker(t, eff)
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	_, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if !errors.Is(err, ErrTUNUnavailable) {
		t.Fatalf("mode-3 up against a refusing broker: %v", err)
	}
	if got := eff.counts(); got["acquire"] != 1 || got["start"] != 1 || got["release"] != 1 {
		t.Errorf("a refused start did not give the scope back: %v", got)
	}
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("a refused mode-3 up left a session: %+v", l.Entries)
	}
}

// The whole path with a broker that can raise the interface: the session comes
// up in mode 3, the registry says so, and Stop takes the interface down and
// gives the scope back before the core goes.
func TestUpMode3ThroughABroker(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	eff := &countingEffects{startOK: true}
	a.Broker = liveBroker(t, eff)
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	r, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if err != nil {
		t.Fatalf("mode-3 up: %v", err)
	}
	// Nothing is published for apps to point at; the record keeps the
	// upstream for the registry's own bookkeeping.
	if r.Endpoints == nil || len(r.Endpoints) != 0 || r.System != 3 {
		t.Errorf("mode-3 published endpoints = %#v, system %d", r.Endpoints, r.System)
	}
	if data, _ := json.Marshal(r); !strings.Contains(string(data), `"endpoints":[]`) || !strings.Contains(string(data), `"system":3`) {
		t.Errorf("mode-3 up --json = %s", data)
	}
	l, _ := a.Status()
	if len(l.Entries) != 1 || l.Entries[0].Record.Mode != 3 {
		t.Fatalf("mode-3 record = %+v", l.Entries)
	}
	if eps := l.Entries[0].Record.Endpoints; len(eps) != 1 || eps[0].Kind != compile.EndpointMixed || eps[0].Port != eff.spec.Upstream.Port {
		t.Errorf("mode-3 record endpoints = %+v", eps)
	}
	// The capture is filed under this session, by the id recovery matches on.
	if eff.spec.Inet4 != tunInet4 || eff.spec.Upstream.Port == 0 {
		t.Errorf("the broker was asked for a different capture: %+v", eff.spec)
	}
	if eff.session != r.ID || l.Entries[0].Record.SessionID != r.ID {
		t.Errorf("capture filed under %q, session %q, record %q", eff.session, r.ID, l.Entries[0].Record.SessionID)
	}
	r.Stop(context.Background())
	if got := eff.counts(); got["stop"] != 1 || got["release"] != 1 {
		t.Errorf("stop did not put the interface back: %v", got)
	}
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("a stopped mode-3 session stayed in the registry: %+v", l.Entries)
	}
}

// countingEffects is a broker backend that records what it was asked, so the
// session's ordering and its teardown can be asserted. It touches no machine.
type countingEffects struct {
	privileged.Unsupported
	startOK    bool
	recoverErr error
	report     privileged.RecoveryReport

	mu      sync.Mutex
	seen    map[string]int
	spec    privileged.TUNSpec
	session string
}

func (e *countingEffects) note(op string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.seen == nil {
		e.seen = map[string]int{}
	}
	e.seen[op]++
}

func (e *countingEffects) counts() map[string]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]int{}
	for k, v := range e.seen {
		out[k] = v
	}
	return out
}

func (e *countingEffects) AcquireScope(string, privileged.ScopeSpec) error {
	e.note("acquire")
	return nil
}

func (e *countingEffects) ReleaseScope(string) error {
	e.note("release")
	return nil
}

func (e *countingEffects) StartTUN(_, session string, spec privileged.TUNSpec) (privileged.TUNInfo, error) {
	e.mu.Lock()
	e.spec = spec
	e.session = session
	e.mu.Unlock()
	e.note("start")
	if e.startOK {
		return privileged.TUNInfo{Interface: "utun7", Gateway: testGateway, Gen: 1, Phase: privileged.PhaseActive}, nil
	}
	return privileged.TUNInfo{}, privileged.ErrUnsupported
}

func (e *countingEffects) StopTUN(string) error {
	e.note("stop")
	return nil
}

func (e *countingEffects) Recover() (privileged.RecoveryReport, error) {
	e.note("recover")
	return e.report, e.recoverErr
}

// The diagnostic says where the component belongs and why it is not there,
// without opening a connection.
func TestPrivilegedComponentReport(t *testing.T) {
	a := testApp(t)
	// This machine: nothing installed, and the reason names the endpoint.
	got := a.PrivilegedComponent()
	if got.Installed || got.Reason == "" || got.Endpoint == "" {
		t.Errorf("this machine's component = %+v", got)
	}
	// A trusted one reads as installed, with no reason to give.
	a.Broker = trustedLink{path: "/var/run/noctis/broker.sock", dialErr: errors.New("not dialled here")}
	got = a.PrivilegedComponent()
	if !got.Installed || got.Reason != "" || got.Endpoint == "" {
		t.Errorf("a trusted component = %+v", got)
	}
	// It reaches the diagnostic and the problem report.
	d, err := a.Doctor(context.Background())
	if err != nil || !d.Privileged.Installed {
		t.Errorf("doctor = %+v (%v)", d.Privileged, err)
	}
	rep, err := a.Report(context.Background())
	if err != nil || !rep.Privileged.Installed {
		t.Errorf("report = %+v (%v)", rep.Privileged, err)
	}
}

// The component's journals live in state this user cannot read, so a
// whole-machine recovery asks it — and a recovery aimed at one session does not.
func TestRecoverAsksThePrivilegedComponent(t *testing.T) {
	a := testApp(t)
	a.SystemProxy = newFakeProxy()

	// No component installed: nothing is asked, and nothing is reported.
	a.Broker = refusingLink{reason: "nothing is listening"}
	out, err := a.Recover(context.Background(), "", false)
	if err != nil || len(out) != 0 {
		t.Fatalf("recovery without a component = %+v (%v)", out, err)
	}

	// One that recovers cleanly reports that the recovery completed. The result
	// carries no count, because the protocol reports none.
	eff := &countingEffects{}
	a.Broker = liveBroker(t, eff)
	out, err = a.Recover(context.Background(), "", false)
	if err != nil || len(out) != 1 || out[0].Component != privilegedComponent || out[0].Outcome != "restored" {
		t.Fatalf("component recovery = %+v (%v)", out, err)
	}
	if out[0].SessionID != "" || len(out[0].Restored) != 0 {
		t.Errorf("the component's result borrowed a session's shape: %+v", out[0])
	}
	if got := eff.counts(); got["recover"] != 1 {
		t.Errorf("the component was not asked to recover: %v", got)
	}

	// A preview says what it would ask and asks nothing.
	out, err = a.Recover(context.Background(), "", true)
	if err != nil || len(out) != 1 || out[0].Outcome != "preview" {
		t.Fatalf("component preview = %+v (%v)", out, err)
	}
	if got := eff.counts(); got["recover"] != 1 {
		t.Errorf("a preview asked the component anyway: %v", got)
	}

	// A recovery aimed at one session is about this user's journals only.
	out, err = a.Recover(context.Background(), "some-session", false)
	if err != nil || len(out) != 0 {
		t.Errorf("a targeted recovery asked the component: %+v (%v)", out, err)
	}
}

// A component that is there but cannot be reached, or fails its own recovery,
// is reported as a failure rather than passed over.
func TestRecoverPrivilegedFailures(t *testing.T) {
	a := testApp(t)
	a.SystemProxy = newFakeProxy()

	a.Broker = trustedLink{dialErr: errors.New("connection refused")}
	out, _ := a.Recover(context.Background(), "", false)
	if len(out) != 1 || out[0].Outcome != "failed" || !strings.Contains(out[0].Reason, "connection refused") {
		t.Fatalf("unreachable component = %+v", out)
	}

	a.Broker = liveBroker(t, &countingEffects{recoverErr: errors.New("a journal would not read")})
	out, _ = a.Recover(context.Background(), "", false)
	if len(out) != 1 || out[0].Outcome != "failed" || !strings.Contains(out[0].Reason, "would not read") {
		t.Fatalf("failing component recovery = %+v", out)
	}
}

// The real link over a socket this user owns: the ownership check is reached
// and refuses it, and a dial refuses it again rather than trusting the caller
// to have asked first.
func TestSystemBrokerRefusesAUserOwnedSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows: serves a unix socket; on Windows the broker serves a named pipe, tested in internal/privileged's transport_windows_test.go")
	}
	dir, err := os.MkdirTemp("", "nb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "broker.sock")
	l, err := privileged.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	b := systemBroker{path: path}
	ok, reason := b.Trusted()
	if ok || !strings.Contains(reason, "not root") {
		t.Errorf("a user-owned socket = %v %q", ok, reason)
	}
	if _, err := b.Dial(); !errors.Is(err, privileged.ErrUntrusted) {
		t.Errorf("dialling a user-owned socket: %v", err)
	}
}

// What the component put back and what it left comes across the protocol and
// reaches the result, so a recovery says more than that it finished.
func TestRecoverCarriesTheComponentsReport(t *testing.T) {
	a := testApp(t)
	a.SystemProxy = newFakeProxy()
	eff := &countingEffects{report: privileged.RecoveryReport{
		Transactions: 2,
		Restored:     []string{"Wi-Fi", "Ethernet"},
		Conflicts:    []string{"USB LAN"},
	}}
	a.Broker = liveBroker(t, eff)

	out, err := a.Recover(context.Background(), "", false)
	if err != nil || len(out) != 1 {
		t.Fatalf("recovery = %+v (%v)", out, err)
	}
	got := out[0]
	// A conflict makes the outcome a conflict, and both lists survive the trip.
	if got.Outcome != "conflicted" {
		t.Errorf("outcome = %q, want conflicted", got.Outcome)
	}
	if len(got.Restored) != 2 || got.Restored[0] != "Wi-Fi" || len(got.Conflicts) != 1 || got.Conflicts[0] != "USB LAN" {
		t.Errorf("report did not survive the protocol: %+v", got)
	}

	// A journal the component could not read is a conflict too: the machine may
	// still be carrying whatever that transaction did.
	eff.report = privileged.RecoveryReport{Transactions: 1, Unreadable: 2}
	out, _ = a.Recover(context.Background(), "", false)
	if len(out) != 1 || out[0].Outcome != "conflicted" || !strings.Contains(out[0].Reason, "2 of its journals") {
		t.Fatalf("unreadable journals = %+v", out)
	}

	// Nothing wrong and nothing to do is a plain restore with an empty list.
	eff.report = privileged.RecoveryReport{}
	out, _ = a.Recover(context.Background(), "", false)
	if len(out) != 1 || out[0].Outcome != "restored" || len(out[0].Restored) != 0 {
		t.Fatalf("an idle recovery = %+v", out)
	}
}

// testGateway is the gateway a fake broker hands back: a port nothing listens
// on (the fake core never dials out) behind credentials the broker would
// accept.
var testGateway = privileged.Upstream{Port: 40999, User: "gwuserAAAAAAAAAAAAAAAAAAAAAAAAAA", Pass: "gwpassBBBBBBBBBBBBBBBBBBBBBBBBBB"}

// recordingConn is a broker connection that writes down every call in order,
// so the session's sequence — and its teardown's — can be asserted whole.
type recordingConn struct {
	info       privileged.TUNInfo
	startErr   error
	acquireErr error
	stopErr    error
	// gw and gwErr answer tun.gateway; watch and watchErr answer tun.watch.
	gw       privileged.TUNInfo
	gwErr    error
	watch    privileged.TUNInfo
	watchErr error

	mu      sync.Mutex
	ops     []string
	session string
	spec    privileged.TUNSpec
}

func (c *recordingConn) note(op string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ops = append(c.ops, op)
}

func (c *recordingConn) calls() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.ops, ",")
}

func (c *recordingConn) AcquireScope(string, privileged.ScopeSpec) error {
	c.note("acquire")
	return c.acquireErr
}

func (c *recordingConn) ReleaseScope(string) error {
	c.note("release")
	return nil
}

func (c *recordingConn) SetSession(id string) {
	c.mu.Lock()
	c.session = id
	c.mu.Unlock()
	c.note("session")
}

func (c *recordingConn) StartTUN(_ string, spec privileged.TUNSpec) (privileged.TUNInfo, error) {
	c.mu.Lock()
	c.spec = spec
	c.mu.Unlock()
	c.note("start")
	return c.info, c.startErr
}

func (c *recordingConn) StopTUN(string) error {
	c.note("stop")
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopErr
}

func (c *recordingConn) TUNGateway() (privileged.TUNInfo, error) {
	c.note("gateway")
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gw, c.gwErr
}

func (c *recordingConn) WatchTUN(since uint64, _ time.Duration) (privileged.TUNInfo, error) {
	c.note("watch")
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.watch, c.watchErr
}

func (c *recordingConn) Recover() (privileged.RecoveryReport, error) {
	return privileged.RecoveryReport{}, nil
}

func (c *recordingConn) Close() error {
	c.note("close")
	return nil
}

// mode3App is an app with a sing-box, a selected server and a broker that
// raises the capture and hands back testGateway.
func mode3App(t *testing.T) (*App, *recordingConn) {
	t.Helper()
	a, _ := upApp(t, "sing-box")
	conn := &recordingConn{info: privileged.TUNInfo{Interface: "utun7", Gateway: testGateway, Gen: 1, Phase: privileged.PhaseActive}}
	a.Broker = trustedLink{dial: func() (BrokerConn, error) { return conn, nil }}
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	return a, conn
}

// sessionConfig reads back the config the session's core was launched with.
func sessionConfig(t *testing.T, a *App, id string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(observe.Open(a.Dirs.Run).SessionDir(id), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func configList(doc map[string]any, key string) []map[string]any {
	var out []map[string]any
	for _, e := range doc[key].([]any) {
		out = append(out, e.(map[string]any))
	}
	return out
}

// The whole teardown, in order, after the capture was raised.
const raisedAndGivenBack = "session,acquire,start,stop,release,close"

// Mode 3 in order: the session id is minted first and is the one the broker
// files the capture under and the registry records; the capture is raised with
// an upstream on the very port the core's only inbound listens on; the core is
// launched dialling the gateway the broker handed back, bound to no interface
// even when the preferences name one; and Stop puts the capture back first.
func TestModeThreeOrder(t *testing.T) {
	a, conn := mode3App(t)
	if _, err := a.Store.Update(0, func(st *store.State) error { st.Preferences.BindInterface = "en0"; return nil }); err != nil {
		t.Fatal(err)
	}
	old := newSessionID
	newSessionID = func() string { return "mode3-session-id" }
	t.Cleanup(func() { newSessionID = old })

	r, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if err != nil {
		t.Fatalf("mode-3 up: %v", err)
	}
	if got := conn.calls(); got != "session,acquire,start" {
		t.Errorf("broker calls before the core = %s", got)
	}
	if r.System != 3 {
		t.Errorf("running system mode = %d", r.System)
	}
	if conn.session != "mode3-session-id" || r.ID != "mode3-session-id" {
		t.Errorf("capture filed under %q, session is %q", conn.session, r.ID)
	}
	l, _ := a.Status()
	if len(l.Entries) != 1 || l.Entries[0].Record.SessionID != conn.session || l.Entries[0].Record.Mode != 3 {
		t.Fatalf("record = %+v", l.Entries)
	}

	doc := sessionConfig(t, a, r.ID)
	ibs := configList(doc, "inbounds")
	if len(ibs) != 1 || ibs[0]["type"] != "mixed" || ibs[0]["listen"] != "127.0.0.1" || ibs[0]["listen_port"] != float64(conn.spec.Upstream.Port) {
		t.Errorf("inbounds = %v, upstream port %d", ibs, conn.spec.Upstream.Port)
	}
	var gw map[string]any
	for _, ob := range configList(doc, "outbounds") {
		if ob["tag"] == compile.GatewayTag {
			gw = ob
		}
		if ob["type"] == "direct" {
			t.Errorf("a mode-3 session dials for itself: %v", ob)
		}
	}
	if gw == nil || gw["server"] != "127.0.0.1" || gw["server_port"] != float64(testGateway.Port) ||
		gw["username"] != testGateway.User || gw["password"] != testGateway.Pass {
		t.Errorf("gateway outbound = %v", gw)
	}
	data, _ := json.Marshal(doc)
	if strings.Contains(string(data), "bind_interface") || strings.Contains(string(data), `"tun"`) {
		t.Errorf("a mode-3 config binds an interface or opens a tun:\n%s", data)
	}

	r.Stop(context.Background())
	if got := conn.calls(); got != raisedAndGivenBack {
		t.Errorf("broker calls through stop = %s", got)
	}
}

// The upstream is the capture's way in and sits on loopback, so the core's
// inbound accepts exactly the spec's credentials — and they stay out of what
// the session publishes. A broker that hands back a gateway without
// credentials gets no core: the session gives the capture back instead.
func TestModeThreeUpstreamNeedsCredentials(t *testing.T) {
	a, conn := mode3App(t)
	r, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if err != nil {
		t.Fatalf("mode-3 up: %v", err)
	}
	ibs := configList(sessionConfig(t, a, r.ID), "inbounds")
	users, _ := ibs[0]["users"].([]any)
	if len(users) != 1 {
		t.Fatalf("upstream users = %v", ibs[0]["users"])
	}
	u := users[0].(map[string]any)
	if u["username"] != conn.spec.Upstream.User || u["password"] != conn.spec.Upstream.Pass {
		t.Errorf("upstream users %v, spec %+v", u, conn.spec.Upstream)
	}
	l, _ := a.Status()
	if len(l.Entries) != 1 {
		t.Fatalf("entries = %+v", l.Entries)
	}
	rec, _ := os.ReadFile(l.Entries[0].Path)
	if len(rec) == 0 || strings.Contains(string(rec), conn.spec.Upstream.Pass) {
		t.Errorf("the record carries the upstream's password (or is missing):\n%s", rec)
	}
	r.Stop(context.Background())

	a, conn = mode3App(t)
	conn.info.Gateway = privileged.Upstream{Port: testGateway.Port}
	if _, err := a.Up(context.Background(), UpInput{SystemMode: 3}); !errors.Is(err, ErrTUNUnavailable) {
		t.Fatalf("a gateway without credentials: %v", err)
	}
	if got := conn.calls(); got != raisedAndGivenBack {
		t.Errorf("broker calls = %s", got)
	}
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("a refused gateway left a session: %+v", l.Entries)
	}
}

// The upstream port is picked free and let go, so another process can take it
// before the core binds. The core then fails to start, and the session must
// fail with it and hand the capture back — stop it, give up the scope, close —
// rather than leave the machine captured with nothing behind the upstream.
func TestModeThreeUpstreamStolen(t *testing.T) {
	a, conn := mode3App(t)
	thief, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer thief.Close()
	stolen := thief.Addr().(*net.TCPAddr).Port
	old := freePort
	t.Cleanup(func() { freePort = old })
	first := true
	freePort = func() (int, error) {
		if first {
			first = false
			return stolen, nil
		}
		return old()
	}
	// The fake core, like sing-box, exits when it cannot bind an inbound.
	if _, err := a.Up(context.Background(), UpInput{SystemMode: 3}); !errors.Is(err, engine.ErrExited) {
		t.Fatalf("mode 3 with its upstream port taken: %v", err)
	}
	if conn.spec.Upstream.Port != stolen {
		t.Fatalf("upstream port %d, want the stolen %d", conn.spec.Upstream.Port, stolen)
	}
	if got := conn.calls(); got != raisedAndGivenBack {
		t.Errorf("broker calls = %s", got)
	}
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("a failed mode-3 start left a session: %+v", l.Entries)
	}
}

// A scope the broker will not lease leaves nothing to give back but the
// connection; a capture it will not start gives the scope back too.
func TestModeThreeRefusalsUnwind(t *testing.T) {
	a, conn := mode3App(t)
	conn.acquireErr = errors.New("the scope is held by another session")
	if _, err := a.Up(context.Background(), UpInput{SystemMode: 3}); !errors.Is(err, ErrTUNUnavailable) || !strings.Contains(err.Error(), "held by another") {
		t.Fatalf("a refused scope: %v", err)
	}
	if got := conn.calls(); got != "session,acquire,close" {
		t.Errorf("broker calls = %s", got)
	}
	a, conn = mode3App(t)
	conn.startErr = errors.New("no capture today")
	if _, err := a.Up(context.Background(), UpInput{SystemMode: 3}); !errors.Is(err, ErrTUNUnavailable) {
		t.Fatalf("a refused capture: %v", err)
	}
	if got := conn.calls(); got != "session,acquire,start,release,close" {
		t.Errorf("broker calls = %s", got)
	}
}

// The refusals that need no broker come before it is asked, so a doomed start
// never flips the machine into fail-closed: a sing-box too old for the gateway
// schema, a profile that does not exist, and listener ports mode 3 cannot
// honour each leave the broker untouched.
func TestModeThreeCheapRefusalsTouchNoBroker(t *testing.T) {
	a, conn := mode3App(t)
	dir := t.TempDir()
	exe, _ := os.Executable()
	if err := testcore.Script(filepath.Join(dir, "sing-box"), "fake sing-box version 1.10.7", exe); err != nil {
		t.Fatal(err)
	}
	a.Cores.InstallDirs = []string{dir}
	if _, err := a.Up(context.Background(), UpInput{SystemMode: 3}); !errors.Is(err, compile.ErrUnsupported) || !strings.Contains(err.Error(), "1.12") {
		t.Fatalf("mode 3 on sing-box 1.10: %v", err)
	}
	if got := conn.calls(); got != "" {
		t.Errorf("an old sing-box reached the broker: %s", got)
	}

	for name, in := range map[string]UpInput{
		"bad profile": {SystemMode: 3, Profile: "no-such-profile"},
		"port":        {SystemMode: 3, Port: 1080},
		"http port":   {SystemMode: 3, HTTPPort: 8080},
	} {
		a, conn := mode3App(t)
		_, err := a.Up(context.Background(), in)
		if err == nil {
			t.Fatalf("%s: mode 3 came up", name)
		}
		if name != "bad profile" && (!errors.Is(err, ErrBadValue) || !strings.Contains(err.Error(), "--port")) {
			t.Errorf("%s: %v", name, err)
		}
		if got := conn.calls(); got != "" {
			t.Errorf("%s reached the broker: %s", name, got)
		}
	}
}

// writeBrowserRecord publishes a browser helper's record, the way a helper
// would.
func writeBrowserRecord(t *testing.T, a *App, id string, pid int, aware bool) {
	t.Helper()
	rec := &observe.Record{SessionID: id, Surface: "browser", Owner: observe.Owner{PID: pid, StartedAt: time.Now().Unix()},
		Lifecycle: observe.Active, StartedAt: 1, TUNAware: aware}
	if err := observe.Open(a.Dirs.Run).Write(rec); err != nil {
		t.Fatal(err)
	}
}

// A live browser helper that does not follow mode 3 would keep dialling the
// adapter the filter blocks, and break with nothing anywhere saying why. Mode
// 3 is refused before the broker is asked anything, naming the upgrade.
func TestModeThreeRefusesLegacyHelper(t *testing.T) {
	a, conn := mode3App(t)
	writeBrowserRecord(t, a, "b0000000-0000-4000-8000-000000000001", os.Getpid(), false)
	_, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if !errors.Is(err, ErrTUNUnavailable) || !strings.Contains(err.Error(), "the browser helper is too old for mode 3; update the noctis extension's helper") {
		t.Fatalf("mode 3 beside a legacy helper: %v", err)
	}
	if got := conn.calls(); got != "" {
		t.Errorf("the broker was asked: %s", got)
	}
}

// Only a live helper that does not know mode 3 stops it: a crashed one's
// stale record, a helper that follows mode 3, and a session of another
// surface are no reason to refuse.
func TestLegacyBrowserIgnoresDeadAndAwareHelpers(t *testing.T) {
	a, _ := mode3App(t)
	reg := observe.Open(a.Dirs.Run)
	if got := legacyBrowser(reg); got != "" {
		t.Errorf("an empty registry: %q", got)
	}
	writeBrowserRecord(t, a, "b0000000-0000-4000-8000-000000000001", deadPID, false)
	writeBrowserRecord(t, a, "b0000000-0000-4000-8000-000000000002", os.Getpid(), true)
	if err := reg.Write(&observe.Record{SessionID: "c0000000-0000-4000-8000-000000000003", Surface: "run",
		Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active}); err != nil {
		t.Fatal(err)
	}
	if got := legacyBrowser(reg); got != "" {
		t.Errorf("legacyBrowser = %q", got)
	}
	writeBrowserRecord(t, a, "b0000000-0000-4000-8000-000000000004", os.Getpid(), false)
	if got := legacyBrowser(reg); !strings.Contains(got, "too old for mode 3") {
		t.Errorf("a live legacy helper: %q", got)
	}
}

// A registry that cannot be read is not evidence of an old helper: the
// registry is discovery, not a lock, and the session that follows writes to
// it and says what is wrong if it cannot.
func TestLegacyBrowserUnreadableRegistry(t *testing.T) {
	a, _ := mode3App(t)
	reg := observe.Open(a.Dirs.Run)
	if err := os.WriteFile(reg.Dir(), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := legacyBrowser(reg); got != "" {
		t.Errorf("an unreadable registry: %q", got)
	}
}

// A browser helper's record is for discovery: noctis neither exports its
// proxy nor stops it, so `env` and `stop` do not count it as a session of
// theirs.
func TestLiveSessionSkipsTheBrowserHelper(t *testing.T) {
	a, _ := mode3App(t)
	writeBrowserRecord(t, a, "b0000000-0000-4000-8000-000000000001", os.Getpid(), true)
	if _, err := a.LiveSession(""); !errors.Is(err, ErrNoLiveSession) {
		t.Errorf("only a browser helper: %v", err)
	}
	if _, err := a.LiveSession("b0000000"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("the browser helper by name: %v", err)
	}
}

// A command run in mode 3 is already captured: it gets no proxy variables —
// a stale one is removed too — and the record stays a mode-3 one.
func TestRunInModeThree(t *testing.T) {
	a, _ := mode3App(t)
	t.Setenv("HTTP_PROXY", "http://stale:1")
	var out, errw strings.Builder
	var mode int
	res, err := a.Run(context.Background(), RunInput{
		UpInput: UpInput{SystemMode: 3},
		Command: command(t, []string{"/bin/sh", "-c", `echo "[$http_proxy][$HTTP_PROXY][$all_proxy][$ALL_PROXY][$https_proxy]"`},
			"expand", "[$http_proxy][$HTTP_PROXY][$all_proxy][$ALL_PROXY][$https_proxy]", "0"),
		Stdout: &out, Stderr: &errw,
	}, func(r *Running) { mode = r.record.Mode }, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.ExitCode != 0 || out.String() != "[][][][][]\n" {
		t.Errorf("exit %d, command saw %q", res.ExitCode, out.String())
	}
	if mode != 3 {
		t.Errorf("a mode-3 run was recorded as mode %d", mode)
	}
}

// A recover that has nothing to put back, while the component holds a capture in
// its grace, says so: the network is blocked until the owner returns or the grace
// ends, and recover does not shorten it (the first root run, review G1).
func TestRecoverSaysWhenACaptureIsInItsGrace(t *testing.T) {
	a := testApp(t)
	a.SystemProxy = newFakeProxy()
	for name, tc := range map[string]struct {
		gw   privileged.TUNInfo
		err  error
		want bool
	}{
		"recovering": {gw: privileged.TUNInfo{Phase: privileged.PhaseRecovering}, want: true},
		"active":     {gw: privileged.TUNInfo{Phase: privileged.PhaseActive}},
		"off":        {gw: privileged.TUNInfo{Phase: privileged.PhaseOff}},
		"unreadable": {err: errors.New("no_tun")},
	} {
		conn := &recordingConn{gw: tc.gw, gwErr: tc.err}
		a.Broker = trustedLink{dial: func() (BrokerConn, error) { return conn, nil }}
		out, err := a.Recover(context.Background(), "", false)
		if err != nil || len(out) != 1 || out[0].Outcome != "restored" || out[0].Recovering != tc.want {
			t.Errorf("%s: %+v (%v), want Recovering=%v", name, out, err, tc.want)
		}
	}
}

// Design §5: with the component dead and a capture on record, the diagnostic
// gives the way out that needs nothing running. It reads no pf, and the stranded
// check connects only when there is a trace.
func TestDoctorFlagsAStrandedCapture(t *testing.T) {
	old, oldSock := captureJournal, socketLeftBehind
	t.Cleanup(func() { captureJournal, socketLeftBehind = old, oldSock })
	a := testApp(t)

	dialed := 0
	dead := trustedLink{dial: func() (BrokerConn, error) { dialed++; return nil, errors.New("connection refused") }}
	alive := trustedLink{dial: func() (BrokerConn, error) { dialed++; return &recordingConn{}, nil }}

	for name, tc := range map[string]struct {
		journal, socket bool
		link            BrokerLink
		want            bool
		dials           int
	}{
		// One dial is the service status, which doctor always asks; the
		// stranded check adds its own only when there is a trace to explain.
		"journal, no answer":       {true, false, dead, true, 2},
		"journal, answers":         {true, false, alive, false, 2},
		"socket left behind, dead": {false, true, dead, true, 2},
		"socket there, answers":    {false, true, alive, false, 2},
		"no journal, no socket":    {false, false, dead, false, 1},
	} {
		captureJournal = func() bool { return tc.journal }
		socketLeftBehind = func() bool { return tc.socket }
		a.Broker = tc.link
		dialed = 0
		d, err := a.Doctor(context.Background())
		if err != nil || d.Privileged.StrandedCapture != tc.want || dialed != tc.dials {
			t.Errorf("%s: stranded=%v dialed=%d (%v), want %v and %d", name, d.Privileged.StrandedCapture, dialed, err, tc.want, tc.dials)
		}
	}
}

func TestCaptureJournalSeam(t *testing.T) {
	// The real check is a stat of the system state directory's journal: on a
	// machine with no component it is false, and it never panics.
	_ = captureJournal()
	_ = socketLeftBehind()
}

// Where mode 3 has no privileged component, the refusal says so instead of
// sending the user to an install that would itself refuse.
func TestModeThreeSupportedOnLinux(t *testing.T) {
	if !ModeThreeSupported("linux") || !ModeThreeSupported("darwin") || !ModeThreeSupported("windows") || ModeThreeSupported("freebsd") {
		t.Fatal("ModeThreeSupported wrong for linux/darwin/windows/freebsd")
	}
	old := modeThreeGOOS
	modeThreeGOOS = "linux"
	t.Cleanup(func() { modeThreeGOOS = old })
	a := testApp(t)
	a.Broker = refusingLink{reason: "nothing at /run/noctis/broker.sock"}
	r := a.tunUnavailable(domain.CoreSingBox)
	if !strings.Contains(r, `run "noctis service install"`) || strings.Contains(r, "not supported") {
		t.Errorf("tunUnavailable = %q", r)
	}
}

func TestModeThreeUnsupportedOS(t *testing.T) {
	old := modeThreeGOOS
	modeThreeGOOS = "freebsd"
	t.Cleanup(func() { modeThreeGOOS = old })

	a := testApp(t)
	a.Broker = refusingLink{reason: "nothing at /run/noctis/broker.sock"}
	const want = "mode 3 is not supported on freebsd"
	r := a.tunUnavailable(domain.CoreSingBox)
	if r != want {
		t.Errorf("tunUnavailable = %q, want %q", r, want)
	}
	if strings.Contains(r, "service install") {
		t.Errorf("reason still points at the install: %q", r)
	}
	if ok, why := a.TUNSupported(); ok || why != want {
		t.Errorf("TUNSupported = %v, %q", ok, why)
	}
	if got := a.PrivilegedComponent().UnsupportedOS; got != "freebsd" {
		t.Errorf("UnsupportedOS = %q", got)
	}
}

func TestTunSpecStackFollowsTheOS(t *testing.T) {
	old := modeThreeGOOS
	t.Cleanup(func() { modeThreeGOOS = old })
	for goos, want := range map[string]string{"linux": "gvisor", "darwin": "system", "windows": "gvisor"} {
		modeThreeGOOS = goos
		spec, err := tunSpec(store.TUNPolicy{})
		if err != nil {
			t.Fatal(err)
		}
		if spec.Stack != want {
			t.Errorf("%s: Stack = %q, want %q", goos, spec.Stack, want)
		}
	}
}

func TestTunSpecBlocksIPv6WhereTheMachineHasItOff(t *testing.T) {
	old := ipv6Off
	t.Cleanup(func() { ipv6Off = old })

	ipv6Off = func() bool { return true }
	spec, err := tunSpec(store.TUNPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if spec.IPv6Policy != "block" || spec.Inet6 != "" {
		t.Fatalf("IPv6 off: policy %q inet6 %q, want block and none", spec.IPv6Policy, spec.Inet6)
	}

	ipv6Off = func() bool { return false }
	spec, err = tunSpec(store.TUNPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if spec.IPv6Policy != "proxy" || spec.Inet6 != tunInet6 {
		t.Fatalf("IPv6 on: policy %q inet6 %q, want proxy and %s", spec.IPv6Policy, spec.Inet6, tunInet6)
	}
}
