package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"noctis/internal/broker/tun"
	"noctis/internal/privileged"
)

var (
	digest = strings.Repeat("ab", 32)
	tunOn  = tunFlags{GID: 4242, Core: "/Library/Application Support/Noctis/cores/sing-box", Digest: digest}
)

// pinDarwinBroker makes the tests that model macOS (launchd, dscl, no capture
// uid) take the macOS paths of the broker's GOOS seams, whatever machine runs them.
func pinDarwinBroker(t *testing.T) {
	t.Helper()
	oldT, oldS, oldO := tunGOOS, serviceGOOS, ownerGOOS
	t.Cleanup(func() { tunGOOS, serviceGOOS, ownerGOOS = oldT, oldS, oldO })
	tunGOOS, serviceGOOS, ownerGOOS = "darwin", "darwin", "darwin"
}

func tunArgs(f tunFlags) []string {
	return []string{"--gateway-gid", strconv.Itoa(f.GID), "--capture-core", f.Core, "--capture-digest", f.Digest}
}

// The three mode 3 flags go together and are held to their shapes, for the
// service and for a manifest alike.
func TestTUNFlagRefusals(t *testing.T) {
	pinDarwinBroker(t)
	var out, errw strings.Builder
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"gid alone":      {[]string{"--gateway-gid", "4242"}, "go together"},
		"no digest":      {[]string{"--gateway-gid", "4242", "--capture-core", "/opt/sb"}, "go together"},
		"gid too big":    {tunArgs(tunFlags{GID: 65536, Core: "/opt/sb", Digest: digest}), "outside 1-65535"},
		"gid negative":   {tunArgs(tunFlags{GID: -1, Core: "/opt/sb", Digest: digest}), "outside 1-65535"},
		"relative core":  {tunArgs(tunFlags{GID: 4242, Core: "sing-box", Digest: digest}), "not an absolute path"},
		"upper digest":   {tunArgs(tunFlags{GID: 4242, Core: "/opt/sb", Digest: strings.ToUpper(digest)}), "lowercase hex"},
		"short digest":   {tunArgs(tunFlags{GID: 4242, Core: "/opt/sb", Digest: "abc"}), "lowercase hex"},
		"gid not number": {[]string{"--gateway-gid", "staff"}, "invalid value"},
	} {
		for _, mode := range [][]string{{"--owner", "501"}, {"--manifest", "launchd", "--owner", "501"}} {
			err := run(append(mode, tc.args...), &out, &errw)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s %v: err = %v, want %q", name, mode, err, tc.want)
			}
		}
	}
}

// --check says whether mode 3 is configured.
func TestCheckModeReportsTUN(t *testing.T) {
	pinDarwinBroker(t)
	rootOwned(t)
	dir := socketDir(t)
	base := []string{"--check", "--owner", "501", "--state", dir, "--endpoint", filepath.Join(dir, "broker.sock")}
	var out, errw strings.Builder
	if err := run(base, &out, &errw); err != nil || !strings.Contains(out.String(), "mode 3 off") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	out.Reset()
	if err := run(append(base, tunArgs(tunOn)...), &out, &errw); err != nil ||
		!strings.Contains(out.String(), "mode 3 gid 4242 core "+tunOn.Core) {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

// A manifest carries the mode 3 flags when given, so the installed service is
// started with them, and none when not.
func TestManifestCarriesTUNFlags(t *testing.T) {
	pinDarwinBroker(t)
	in := sample
	in.TUN = tunOn
	unit, err := manifest("systemd", in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unit, `--gateway-gid 4242 --capture-core "/Library/Application Support/Noctis/cores/sing-box" --capture-digest `+digest) {
		t.Errorf("unit:\n%s", unit)
	}
	plist, _ := manifest("launchd", in)
	for _, want := range []string{"<string>--gateway-gid</string>", "<string>4242</string>", "<string>" + digest + "</string>"} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist is missing %q:\n%s", want, plist)
		}
	}
	plain, _ := manifest("systemd", sample)
	if strings.Contains(plain, "gateway-gid") {
		t.Errorf("mode 3 flags without mode 3:\n%s", plain)
	}
	var out, errw strings.Builder
	if err := run(append([]string{"--manifest", "launchd", "--owner", "501"}, tunArgs(tunOn)...), &out, &errw); err != nil ||
		!strings.Contains(out.String(), "<string>--capture-digest</string>") {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

// cmdPF is the filter the service drives in these tests: in memory, with the
// failures a test sets.
type cmdPF struct {
	mu         sync.Mutex
	rules      string
	flushes    int
	flushErr   error
	releaseErr error
}

func (p *cmdPF) Render(iface string, gatewayGID int, lan string) (string, error) {
	return tun.RenderAnchor(iface, gatewayGID, lan)
}

func (p *cmdPF) Verify(rendered, readBack string) error {
	return tun.VerifyLoaded(rendered, readBack)
}

func (p *cmdPF) Enable() (string, error) { return "9", nil }
func (p *cmdPF) Load(_, r string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rules = r
	return nil
}
func (p *cmdPF) Rules(string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rules, nil
}
func (p *cmdPF) Hooked() error           { return nil }
func (p *cmdPF) Enabled() (bool, error)  { return true, nil }
func (p *cmdPF) KillStates(string) error { return nil }
func (p *cmdPF) Flush(string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flushes++
	return p.flushErr
}
func (p *cmdPF) Release(string) error { return p.releaseErr }

func (p *cmdPF) loaded() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rules
}

func (p *cmdPF) flushed() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.flushes
}

type noRoute struct{}

func (noRoute) DefaultVia() (string, error)   { return "en0", nil }
func (noRoute) Interfaces() ([]string, error) { return nil, nil }
func (noRoute) Exists(string) bool            { return false }
func (noRoute) IsCapture(string, bool) bool   { return false }

// deadCore never comes up.
type deadCore struct{}

func (c *deadCore) Start([]byte) (string, error) { return "", errors.New("the fake core cannot start") }
func (c *deadCore) Exited() <-chan error         { return nil }
func (c *deadCore) Stop() error                  { return nil }
func (c *deadCore) Healthy() error               { return errors.New("not running") }
func (c *deadCore) Log() string                  { return "" }

// fakeTUN swaps the service's mode 3 seams for fakes and records what the
// capture was built with.
func fakeTUN(t *testing.T, pf *cmdPF, core func() tun.Capture) *[]string {
	t.Helper()
	oldPF, oldProbe, oldCap, oldPS, oldFlush, oldRes := tunPF, tunProbe, tunCapture, tunPS, tunFlushDNS, tunResolvers
	t.Cleanup(func() {
		tunPF, tunProbe, tunCapture, tunPS, tunFlushDNS, tunResolvers = oldPF, oldProbe, oldCap, oldPS, oldFlush, oldRes
	})
	// The real flush would HUP this machine's mDNSResponder.
	tunFlushDNS = func() func() error { return nil }
	tunResolvers = func() func() ([]netip.Addr, error) { return nil }
	oldPin := tunPinGateway
	t.Cleanup(func() { tunPinGateway = oldPin })
	tunPinGateway = func() (tun.PinFunc, tun.UnpinFunc) { return nil, nil }
	oldGatewayRoute := tunGatewayRoute
	t.Cleanup(func() { tunGatewayRoute = oldGatewayRoute })
	tunGatewayRoute = func() (tun.FindGatewayRouteFunc, tun.RestoreGatewayRouteFunc) { return nil, nil }
	// The real override would write this machine's dynamic store.
	oldOverride := tunDNSOverride
	t.Cleanup(func() { tunDNSOverride = oldOverride })
	tunDNSOverride = func() (tun.DNSApplyFunc, tun.DNSRestoreFunc) { return nil, nil }
	var mu sync.Mutex
	built := &[]string{}
	if core == nil {
		core = func() tun.Capture { return &deadCore{} }
	}
	tunPS = func(_ context.Context, _ string, args ...string) (string, string, error) {
		mu.Lock()
		defer mu.Unlock()
		*built = append(*built, "ps "+strings.Join(args, " "))
		if runtime.GOOS == "windows" {
			return "[]", "", nil // Windows' process list is JSON (tun.orphansFromJSON)
		}
		return "  1 0 /sbin/launchd\n", "", nil
	}
	// The linux seams are off by default: they would run nft, resolvectl and ip.
	oldWatch, oldWant, oldClean, oldReply := tunFilterWatch, tunWantDNS, tunCleanRoutes, tunReplyRule
	t.Cleanup(func() {
		tunFilterWatch, tunWantDNS, tunCleanRoutes, tunReplyRule = oldWatch, oldWant, oldClean, oldReply
	})
	tunFilterWatch = func() func(<-chan struct{}) <-chan struct{} { return nil }
	tunWantDNS = func() func() (tun.DNSOverride, error) { return nil }
	tunCleanRoutes = func() func() error { return nil }
	tunReplyRule = func() func() error { return nil }
	// The real one would remove a Wintun device of the machine's (Windows).
	oldClear := tunClearDevice
	t.Cleanup(func() { tunClearDevice = oldClear })
	tunClearDevice = func() func() error { return nil }
	// The real keeper would run nft.
	oldKeep := tunConntrack
	t.Cleanup(func() { tunConntrack = oldKeep })
	tunConntrack = func() *tun.ConntrackKeeper { return nil }
	oldBoot := tunBootID
	t.Cleanup(func() { tunBootID = oldBoot })
	tunBootID = func() func() string { return nil }
	tunPF = func(string) tun.PF { return pf }
	tunProbe = func() tun.RouteProbe { return noRoute{} }
	tunCapture = func(c, dg string, uid, gid int, dir string, _ tun.RouteProbe) tun.Capture {
		mu.Lock()
		defer mu.Unlock()
		*built = append(*built, c, dg, strconv.Itoa(gid), dir)
		return core()
	}
	return built
}

// serveTUN runs the service with mode 3 on over the fakes and returns a
// client and the service's log.
func serveTUN(t *testing.T, dir string) (*privileged.Client, *lockedBuilder, func()) {
	t.Helper()
	endpoint := filepath.Join(dir, "broker.sock")
	l, err := privileged.Listen(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	out := &lockedBuilder{}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, dir, uidOwners(os.Getuid()), tunOn, out) }()
	sock, err := net.Dial("unix", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	// The service is stopped first and the client's socket closed after, the
	// way a broker going away leaves its owners' connections behind; the
	// close is then given a moment to be served.
	return privileged.NewClient(sock), out, func() {
		stop()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("the service did not stop")
		}
		sock.Close()
		time.Sleep(50 * time.Millisecond)
	}
}

type lockedBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuilder) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuilder) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// With the flags, the service recovers mode 3 before it serves and hands the
// TUN operations to a real Manager: a start reaches the capture it builds
// from the flags, and its failure comes back as a rollback, not as
// "unsupported".
func TestServeWithTUN(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("mode 3 is darwin's")
	}
	pf := &cmdPF{releaseErr: errors.New("token \x1b[31mgone\x1b[0m")}
	built := fakeTUN(t, pf, nil)
	dir := socketDir(t)
	cl, out, stop := serveTUN(t, dir)
	defer stop()
	if err := cl.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"}); err != nil {
		t.Fatal(err)
	}
	if pf.flushed() != 1 {
		t.Fatalf("recovery flushed %d times before serving", pf.flushed())
	}
	cl.SetSession("s-1")
	spec := privileged.TUNSpec{Inet4: "172.19.0.1/30", MTU: 9000, Stack: "system", IPv6Policy: "block",
		LANPolicy: "respect-rules", DNS: "1.1.1.1",
		Upstream: privileged.Upstream{Port: 41080, User: strings.Repeat("u", 32), Pass: strings.Repeat("p", 32)}}
	var perr *privileged.Error
	if _, err := cl.StartTUN("machine/tun", spec); !errors.As(err, &perr) || perr.Code != privileged.CodeInternal ||
		!strings.Contains(perr.Message, "the fake core cannot start") {
		t.Fatalf("start: %v", err)
	}
	want := []string{"ps -axww -o pid=,uid=,command=", tunOn.Core, digest, "4242", filepath.Join(dir, "capture")}
	if strings.Join(*built, "|") != strings.Join(want, "|") {
		t.Fatalf("capture built with %v, want %v", *built, want)
	}
	if fi, err := os.Stat(filepath.Join(dir, "capture")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("capture dir: %v %v", fi, err)
	}
	// The pf reference that could not be given back was reported, cleaned.
	log := out.String()
	if !strings.Contains(log, "mode 3: pf's enable reference was not given back") || strings.Contains(log, "\x1b") {
		t.Fatalf("log:\n%q", log)
	}
}

// A recovery that cannot flush is said out loud and the service serves; a
// capture directory that cannot be made leaves mode 3 off, not the service.
func TestServeTUNProblemsAreNotFatal(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("mode 3 is darwin's")
	}
	fakeTUN(t, &cmdPF{flushErr: errors.New("pf wedged")}, nil)
	cl, out, stop := serveTUN(t, socketDir(t))
	if _, err := cl.Status(); err != nil {
		t.Fatal(err)
	}
	stop()
	if !strings.Contains(out.String(), "mode 3 recovery reported a problem") {
		t.Fatalf("log:\n%s", out.String())
	}

	fakeTUN(t, &cmdPF{}, nil)
	dir := socketDir(t)
	if err := os.WriteFile(filepath.Join(dir, "capture"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cl, out, stop = serveTUN(t, dir)
	defer stop()
	cl.SetSession("s-1")
	_ = cl.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"})
	if _, err := cl.TUNGateway(); err == nil {
		t.Fatal("mode 3 answered without a Manager")
	}
	if !strings.Contains(out.String(), "mode 3 is off") {
		t.Fatalf("log:\n%s", out.String())
	}
}

// The real seams build what they name and touch nothing.
func TestTUNSeamDefaults(t *testing.T) {
	if tunPF(tunOn.Core) == nil || tunProbe() == nil || tunCapture(tunOn.Core, digest, 0, 4242, t.TempDir(), nil) == nil {
		t.Fatal("a default seam built nothing")
	}
}

// liveCore comes up on utun9 and records its stop.
type liveCore struct {
	mu      sync.Mutex
	stopped bool
	stopErr error
	exited  chan error
	once    sync.Once
}

func (c *liveCore) Start([]byte) (string, error) { return "utun9", nil }
func (c *liveCore) Exited() <-chan error         { return c.exited }
func (c *liveCore) Healthy() error               { return nil }
func (c *liveCore) Log() string                  { return "" }
func (c *liveCore) Stop() error {
	c.mu.Lock()
	c.stopped = true
	c.mu.Unlock()
	c.once.Do(func() { c.exited <- nil; close(c.exited) })
	return c.stopErr
}

func (c *liveCore) wasStopped() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopped
}

// Stopping the service stops the capture core, which launchd would not reap,
// and nothing else: the anchor is not flushed and the journal still holds the
// session for the next broker's grace.
func TestServeShutdownStopsTheCoreOnly(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("mode 3 is darwin's")
	}
	for _, stopErr := range []error{nil, errors.New("did not exit after SIGKILL")} {
		pf := &cmdPF{}
		core := &liveCore{exited: make(chan error, 1), stopErr: stopErr}
		fakeTUN(t, pf, func() tun.Capture { return core })
		dir := socketDir(t)
		cl, out, stop := serveTUN(t, dir)
		_ = cl.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"})
		cl.SetSession("s-1")
		spec := privileged.TUNSpec{Inet4: "172.19.0.1/30", MTU: 9000, Stack: "system", IPv6Policy: "block",
			LANPolicy: "respect-rules", DNS: "1.1.1.1",
			Upstream: privileged.Upstream{Port: 41080, User: strings.Repeat("u", 32), Pass: strings.Repeat("p", 32)}}
		if _, err := cl.StartTUN("machine/tun", spec); err != nil {
			t.Fatal(err)
		}
		flushes := pf.flushed()
		stop()
		if !core.wasStopped() {
			t.Fatal("the core outlived the broker")
		}
		// The owner's connection ending after the shutdown restores nothing.
		if pf.flushed() != flushes || !strings.Contains(pf.loaded(), "on utun9 all") {
			t.Fatalf("the filter was touched on shutdown: %d flushes, %q", pf.flushed(), pf.loaded())
		}
		rec, err := tun.Load(dir)
		if err != nil || rec == nil || rec.Phase != tun.Active {
			t.Fatalf("journal after shutdown: %+v %v", rec, err)
		}
		if stopErr != nil && !strings.Contains(out.String(), "did not exit after SIGKILL") {
			t.Fatalf("a failed stop was not logged:\n%s", out.String())
		}
	}
}

// The flush and the resolver reader the service hands its Manager are the ones
// the seams name: a recovery that finds no record flushes the stray anchor and
// the resolver cache, and a capture being configured reads the resolvers.
func TestServeWiresTheFlushAndTheResolverReader(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("mode 3 is darwin's")
	}
	built := fakeTUN(t, &cmdPF{}, nil)
	_ = built
	var mu sync.Mutex
	flushes, reads := 0, 0
	tunFlushDNS = func() func() error {
		return func() error { mu.Lock(); flushes++; mu.Unlock(); return nil }
	}
	tunResolvers = func() func() ([]netip.Addr, error) {
		return func() ([]netip.Addr, error) {
			mu.Lock()
			reads++
			mu.Unlock()
			return []netip.Addr{netip.MustParseAddr("10.50.0.1")}, nil
		}
	}
	pins, finds, restored := 0, 0, []tun.GatewayRoute{}
	gwRoute := tun.GatewayRoute{Address: "10.50.0.1", Interface: "en0"}
	tunGatewayRoute = func() (tun.FindGatewayRouteFunc, tun.RestoreGatewayRouteFunc) {
		return func([]netip.Addr) (*tun.GatewayRoute, error) { mu.Lock(); finds++; mu.Unlock(); return &gwRoute, nil },
			func(r tun.GatewayRoute) error { mu.Lock(); restored = append(restored, r); mu.Unlock(); return nil }
	}
	tunPinGateway = func() (tun.PinFunc, tun.UnpinFunc) {
		return func([]netip.Addr) (*tun.ScopedRoute, error) { mu.Lock(); pins++; mu.Unlock(); return nil, nil },
			func(tun.ScopedRoute) error { return nil }
	}
	// The recovery that finds no record removes the broker's own DNS entry too.
	removes := 0
	tunDNSOverride = func() (tun.DNSApplyFunc, tun.DNSRestoreFunc) {
		return func(tun.DNSOverride) error { return nil },
			func(o tun.DNSOverride) error {
				mu.Lock()
				defer mu.Unlock()
				if o != tun.WantedDNSOverride() {
					t.Errorf("restore of %+v", o)
				}
				removes++
				return nil
			}
	}
	cl, _, stop := serveTUN(t, socketDir(t))
	defer stop()
	if err := cl.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if removes != 1 {
		t.Fatalf("recovery with no record removed the DNS override %d times, want 1", removes)
	}
	if flushes != 1 {
		t.Fatalf("recovery with no record flushed the resolver cache %d times, want 1", flushes)
	}
	mu.Unlock()
	cl.SetSession("s-1")
	spec := privileged.TUNSpec{Inet4: "172.19.0.1/30", MTU: 9000, Stack: "system", IPv6Policy: "block",
		LANPolicy: "respect-rules", DNS: "1.1.1.1",
		Upstream: privileged.Upstream{Port: 41080, User: strings.Repeat("u", 32), Pass: strings.Repeat("p", 32)}}
	_, _ = cl.StartTUN("machine/tun", spec) // the fake core cannot start; the config was built first
	mu.Lock()
	defer mu.Unlock()
	if reads != 1 {
		t.Fatalf("the resolvers were read %d times for one capture, want 1", reads)
	}
	_ = pins // the fake core cannot start, so the pin (which follows the start) is not reached
	// The system's route is read before the start and put back by the rollback.
	if finds != 1 || len(restored) != 1 || restored[0] != gwRoute {
		t.Errorf("the gateway's route was read %d times and put back as %v", finds, restored)
	}
}

// A recovery that fails at boot is retried on its own. On the first real
// reboot `ps` did not finish within its timeout while the machine was still
// starting, and the service sat blocked until someone ran a recover by hand.
func TestServeRetriesAFailedStartupRecovery(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("mode 3 is darwin's")
	}
	old := recoverRetry
	recoverRetry = 20 * time.Millisecond
	t.Cleanup(func() { recoverRetry = old })
	fakeTUN(t, &cmdPF{}, nil)
	var calls atomic.Int32
	tunPS = func(context.Context, string, ...string) (string, string, error) {
		if calls.Add(1) <= 2 { // both startup recoveries, as on the real boot
			return "", "", errors.New("signal: killed")
		}
		return "  1 0 /sbin/launchd\n", "", nil
	}
	cl, out, stop := serveTUN(t, socketDir(t))
	defer stop()
	deadline := time.Now().Add(2 * time.Second)
	for {
		info, err := cl.Status()
		if err != nil {
			t.Fatal(err)
		}
		if info.TUN != nil && info.TUN.Phase != privileged.PhaseBlocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still blocked after the sweep could run; log:\n%s", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), "mode 3 recovered on retry") {
		t.Errorf("the retry's success was not logged:\n%s", out.String())
	}
}

// The capture directory's parent must be reachable by the core's user: on
// linux that is the runtime directory (root 0755), not the 0700 state
// directory; macOS keeps it under the state directory.
func TestCaptureDirByOS(t *testing.T) {
	if got, shared, err := captureDirFor("linux", "/var/lib/noctis", "/run/noctis"); err != nil || !shared || got != "/run/noctis/capture" {
		t.Fatalf("linux: %q %v %v", got, shared, err)
	}
	// The state directory is this OS's own path: darwin's rule is shared with
	// every OS but linux.
	if got, shared, err := captureDirFor("darwin", "/var/lib/noctis", "/run/noctis"); err != nil || shared || got != filepath.Join("/var/lib/noctis", "capture") {
		t.Fatalf("darwin: %q %v %v", got, shared, err)
	}
	// A listener with no filesystem path gives "." for its directory.
	if _, _, err := captureDirFor("linux", "/var/lib/noctis", "."); err == nil {
		t.Fatal("a relative runtime directory was accepted")
	}
	if _, _, err := captureDirFor("linux", "/var/lib/noctis", ""); err == nil {
		t.Fatal("an empty runtime directory was accepted")
	}
}

func pinLinuxCaptureDir(t *testing.T) {
	t.Helper()
	old := captureDirIn
	t.Cleanup(func() { captureDirIn = old })
	captureDirIn = func(state, runDir string) (string, bool, error) { return captureDirFor("linux", state, runDir) }
}

// The capture directory is the core user's after the first start and /run
// survives a service restart, so a second newTUN must accept it.
func TestNewTUNLinuxTwiceOnTheSameDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows: linux keeps the capture directory under /run with POSIX modes; Windows secures its own (tun TestEnsureCaptureDir)")
	}
	fakeTUN(t, &cmdPF{}, nil)
	pinLinuxCaptureDir(t)
	state, run := t.TempDir(), t.TempDir()
	tf := tunOn
	tf.UID = os.Getuid()
	for i := 0; i < 2; i++ {
		if _, err := newTUN(state, run, tf, io.Discard); err != nil {
			t.Fatalf("newTUN #%d: %v", i+1, err)
		}
	}
	if fi, err := os.Stat(filepath.Join(run, "capture")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("capture dir: %v %v", fi, err)
	}
	if _, err := newTUN(state, "relative", tf, io.Discard); err == nil {
		t.Fatal("a relative runtime directory was accepted")
	}
}

// systemd removes the RuntimeDirectory when the service stops, and the
// uninstall recovery runs after that: a missing runtime directory is made.
func TestNewTUNLinuxCreatesAMissingRuntimeDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows: linux keeps the capture directory under /run with POSIX modes; Windows secures its own (tun TestEnsureCaptureDir)")
	}
	fakeTUN(t, &cmdPF{}, nil)
	pinLinuxCaptureDir(t)
	run := filepath.Join(t.TempDir(), "run", "noctis")
	tf := tunOn
	tf.UID = os.Getuid()
	if _, err := newTUN(t.TempDir(), run, tf, io.Discard); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(run); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("runtime dir: %v %v", fi, err)
	}
}

// The linux pieces reach the Manager: the filter's watcher and its re-check
// interval, the DNS selector, the route cleaner and the core's uid.
func TestNewTUNWiresTheLinuxSeams(t *testing.T) {
	fakeTUN(t, &cmdPF{}, nil)
	oldGOOS := tunGOOS
	t.Cleanup(func() { tunGOOS = oldGOOS })
	tunGOOS = "linux"
	watch := func(<-chan struct{}) <-chan struct{} { return nil }
	tunFilterWatch = func() func(<-chan struct{}) <-chan struct{} { return watch }
	tunWantDNS = func() func() (tun.DNSOverride, error) {
		return func() (tun.DNSOverride, error) { return tun.DNSOverride{}, tun.ErrNoDNSOverride }
	}
	cleaned := 0
	tunCleanRoutes = func() func() error { return func() error { cleaned++; return nil } }
	tf := tunOn
	tf.UID = 960
	cfg := tunConfig("/state", "/run/noctis/capture", tf, io.Discard)
	if cfg.FilterChanges == nil || cfg.WantDNS == nil || cfg.CleanRoutes == nil {
		t.Fatalf("seams not wired: %+v", cfg)
	}
	if cfg.FilterCheck != filterCheckEvery || cfg.CaptureUID != 960 {
		t.Errorf("FilterCheck %v CaptureUID %d", cfg.FilterCheck, cfg.CaptureUID)
	}
	if _, err := cfg.WantDNS(); !errors.Is(err, tun.ErrNoDNSOverride) {
		t.Errorf("WantDNS is not the seam's: %v", err)
	}
	if err := cfg.CleanRoutes(); err != nil || cleaned != 1 {
		t.Errorf("CleanRoutes is not the seam's: %v %d", err, cleaned)
	}
	// macOS gets the timer but no watcher.
	tunGOOS = "darwin"
	cfg = tunConfig("/state", "/run/noctis/capture", tf, io.Discard)
	if cfg.FilterCheck != filterCheckEvery || cfg.FilterChanges != nil {
		t.Errorf("darwin guard wiring: FilterCheck %v FilterChanges set %v", cfg.FilterCheck, cfg.FilterChanges != nil)
	}
}

// --capture-uid is linux's: required there for mode 3, refused on macOS.
func TestCaptureUIDFlag(t *testing.T) {
	old := tunGOOS
	t.Cleanup(func() { tunGOOS = old })
	var out, errw strings.Builder
	tunGOOS = "linux"
	args := append([]string{"--manifest", "systemd", "--owner", "1000"}, tunArgs(tunOn)...)
	err := run(args, &out, &errw)
	if err == nil || !strings.Contains(err.Error(), "required on linux") {
		t.Errorf("no uid on linux: %v", err)
	}
	out.Reset()
	if err := run(append(args, "--capture-uid", "960"), &out, &errw); err != nil ||
		!strings.Contains(out.String(), "--capture-uid 960") {
		t.Errorf("linux form: %v\n%s", err, out.String())
	}
	if err := run(append(args, "--capture-uid", "70000"), &out, &errw); err == nil ||
		!strings.Contains(err.Error(), "1-65535") {
		t.Errorf("uid too big: %v", err)
	}
	tunGOOS = "darwin"
	err = run(append([]string{"--manifest", "launchd", "--owner", "501"}, append(tunArgs(tunOn), "--capture-uid", "960")...), &out, &errw)
	if err == nil || !strings.Contains(err.Error(), "for linux only") {
		t.Errorf("uid on darwin: %v", err)
	}
}

// orderPF records the recovery's flush into a log shared with the keeper.
type orderPF struct {
	cmdPF
	log *orderLog
}

func (p *orderPF) Flush(a string) error {
	p.log.add("recover")
	return p.cmdPF.Flush(a)
}

type orderLog struct {
	mu sync.Mutex
	ev []string
}

func (l *orderLog) add(e string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ev = append(l.ev, e)
}

func (l *orderLog) get() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.ev, ",")
}

func recordingKeeper(log *orderLog, fail error) func() *tun.ConntrackKeeper {
	return func() *tun.ConntrackKeeper {
		return tun.NewConntrackKeeper(func(_ context.Context, _ string, args ...string) (string, string, error) {
			log.add(strings.Join(args, " "))
			return "", "", fail
		})
	}
}

// Linux tracks connections only while a ruleset uses conntrack, so the keeper
// must be on before mode 3's recovery loads its table, or an open session is
// picked up mid-stream and reset.
func TestServeKeepsConntrackBeforeRecovery(t *testing.T) {
	pinDarwinBroker(t) // the capture directory and recovery then run on any host
	for name, tc := range map[string]struct {
		goos string
		want string
	}{
		"linux":  {"linux", "-f -,recover"},
		"darwin": {"darwin", "recover"},
	} {
		log := &orderLog{}
		fakeTUN(t, &cmdPF{}, nil)
		pf := &orderPF{log: log}
		tunPF = func(string) tun.PF { return pf }
		tunConntrack = recordingKeeper(log, nil)
		tunGOOS = tc.goos
		_, _, stop := serveTUN(t, socketDir(t))
		stop()
		if got := log.get(); !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s: order %q, want it to start with %q", name, got, tc.want)
		}
	}
}

// A keeper that cannot load is logged and the service serves: mode 3 still
// fails closed, only the SSH residual widens.
func TestServeContinuesWhenTheKeeperFails(t *testing.T) {
	pinDarwinBroker(t)
	log := &orderLog{}
	fakeTUN(t, &cmdPF{}, nil)
	tunConntrack = recordingKeeper(log, errors.New("exit status 1"))
	tunGOOS = "linux"
	cl, out, stop := serveTUN(t, socketDir(t))
	defer stop()
	if _, err := cl.Status(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "keeping connection tracking on failed:") {
		t.Errorf("the failure was not logged:\n%s", out.String())
	}
}

// The Manager puts the conntrack keeper back before each load of its filter,
// so linux hands it the keeper's Ensure and macOS nothing.
func TestTunConfigWiresKeepTracking(t *testing.T) {
	fakeTUN(t, &cmdPF{}, nil)
	oldGOOS, oldKeep := tunGOOS, tunConntrack
	t.Cleanup(func() { tunGOOS, tunConntrack = oldGOOS, oldKeep })
	log := &orderLog{}
	tunConntrack = recordingKeeper(log, nil)
	tunGOOS = "linux"
	cfg := tunConfig("/state", "/run/noctis/capture", tunOn, io.Discard)
	if cfg.KeepTracking == nil {
		t.Fatal("linux has no KeepTracking")
	}
	if err := cfg.KeepTracking(); err != nil || log.get() != "-f -" {
		t.Errorf("KeepTracking is not the keeper's Ensure: %v %q", err, log.get())
	}
	tunConntrack = func() *tun.ConntrackKeeper { return nil }
	if cfg = tunConfig("/state", "/run/noctis/capture", tunOn, io.Discard); cfg.KeepTracking != nil {
		t.Error("no keeper, yet KeepTracking is set")
	}
	tunGOOS = "darwin"
	tunConntrack = recordingKeeper(log, nil)
	if cfg = tunConfig("/state", "/run/noctis/capture", tunOn, io.Discard); cfg.KeepTracking != nil {
		t.Error("darwin has KeepTracking")
	}
}

// Review H3 and T4: Windows gets the guard's 5 s check, so a set the adapters
// changed is put back, and the WFP change notifications, so a filter another
// program removed is put back at once.
func TestNewTUNWiresTheWindowsGuard(t *testing.T) {
	fakeTUN(t, &cmdPF{}, nil)
	oldGOOS := tunGOOS
	t.Cleanup(func() { tunGOOS = oldGOOS })
	tunGOOS = "windows"
	watched := false
	tunFilterWatch = func() func(<-chan struct{}) <-chan struct{} {
		return func(<-chan struct{}) <-chan struct{} { watched = true; return nil }
	}
	cfg := tunConfig(t.TempDir(), t.TempDir(), tunOn, io.Discard)
	if cfg.FilterCheck != filterCheckEvery || filterCheckEvery != 5*time.Second || cfg.FilterChanges == nil {
		t.Fatalf("Windows guard: interval %v, notifications %t", cfg.FilterCheck, cfg.FilterChanges != nil)
	}
	if cfg.FilterChanges(nil); !watched {
		t.Fatal("FilterChanges is not the seam's watcher")
	}
}
