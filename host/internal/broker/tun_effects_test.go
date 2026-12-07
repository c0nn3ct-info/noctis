package broker

import (
	"errors"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/broker/tun"
	"noctis/internal/privileged"
)

// memPF is a packet filter held in memory: one anchor, and a flush that can be
// told to fail.
type memPF struct {
	mu       sync.Mutex
	rules    string
	flushErr error
	released []string
}

func (p *memPF) Render(iface string, gatewayGID int, lan string) (string, error) {
	return tun.RenderAnchor(iface, gatewayGID, lan)
}

func (p *memPF) Verify(rendered, readBack string) error {
	return tun.VerifyLoaded(rendered, readBack)
}

func (p *memPF) Enable() (string, error) { return "77", nil }
func (p *memPF) Load(_, rules string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rules = rules
	return nil
}
func (p *memPF) Rules(string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rules, nil
}
func (p *memPF) Hooked() error           { return nil }
func (p *memPF) Enabled() (bool, error)  { return true, nil }
func (p *memPF) KillStates(string) error { return nil }
func (p *memPF) Flush(string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.flushErr != nil {
		return p.flushErr
	}
	p.rules = ""
	return nil
}
func (p *memPF) Release(tok string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.released = append(p.released, tok)
	return nil
}

func (p *memPF) setFlush(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flushErr = err
}

func (p *memPF) loaded() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rules
}

// stillProbe is a route that never goes through a capture, so a teardown sees
// it leave at once.
type stillProbe struct{}

func (stillProbe) DefaultVia() (string, error)   { return "en0", nil }
func (stillProbe) Interfaces() ([]string, error) { return []string{"lo0", "en0"}, nil }
func (stillProbe) Exists(string) bool            { return true }
func (stillProbe) IsCapture(string, bool) bool   { return true }

// oneRun is a capture core that comes up on utun9 and runs until stopped.
type oneRun struct {
	exited chan error
	once   sync.Once
}

func (c *oneRun) Start([]byte) (string, error) { return "utun9", nil }
func (c *oneRun) Exited() <-chan error         { return c.exited }
func (c *oneRun) Stop() error {
	c.once.Do(func() { c.exited <- nil; close(c.exited) })
	return nil
}
func (c *oneRun) Healthy() error { return nil }
func (c *oneRun) Log() string    { return "" }

var tunSpec = privileged.TUNSpec{Inet4: "172.19.0.1/30",
	MTU: 9000, Stack: "system", IPv6Policy: "block", LANPolicy: "respect-rules", DNS: "1.1.1.1",
	Upstream: privileged.Upstream{Port: 41080, User: strings.Repeat("u", 32), Pass: strings.Repeat("p", 32)}}

// withTUN is the real effects over a Manager driving the fakes.
func withTUN(t *testing.T) (*SystemEffects, *memPF) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("mode 3 is darwin's")
	}
	dir := t.TempDir()
	pf := &memPF{}
	m := tun.NewManager(tun.ManagerConfig{
		StateDir: dir, PF: pf, Probe: stillProbe{}, GatewayGID: 4242,
		NewCapture: func() tun.Capture { return &oneRun{exited: make(chan error, 1)} },
	})
	return NewSystemEffects(newFakeSP(), dir).WithTUN(m), pf
}

// With a Manager, the TUN operations are real: a start under a tun lease
// raises the capture, the reads and the status see it, and a stop restores.
func TestTUNDelegatesToTheManager(t *testing.T) {
	e, pf := withTUN(t)
	if _, err := e.StartTUN("machine/tun", "s-1", tunSpec); !errors.Is(err, errNoScope) {
		t.Fatalf("start with no lease: %v", err)
	}
	_ = e.AcquireScope("machine/proxy", privileged.ScopeSpec{Kind: "proxy"})
	if _, err := e.StartTUN("machine/proxy", "s-1", tunSpec); !errors.Is(err, errNotTUNScope) {
		t.Fatalf("start under a proxy lease: %v", err)
	}
	_ = e.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"})
	info, err := e.StartTUN("machine/tun", "s-1", tunSpec)
	if err != nil || info.Phase != privileged.PhaseActive || info.Interface != "utun9" {
		t.Fatalf("start: %+v %v", info, err)
	}
	if !strings.Contains(pf.loaded(), "on utun9 all") {
		t.Fatalf("anchor %q", pf.loaded())
	}
	if got, err := e.TUNState(); err != nil || got != info {
		t.Fatalf("state %+v %v", got, err)
	}
	if got, err := e.WatchTUN(0, time.Now().Add(time.Second)); err != nil || got != info {
		t.Fatalf("watch %+v %v", got, err)
	}
	st, _ := e.Status()
	var tunScope *privileged.ScopeStatus
	for i := range st.Scopes {
		if st.Scopes[i].Scope == "machine/tun" {
			tunScope = &st.Scopes[i]
		}
	}
	if tunScope == nil || tunScope.Applied != "tun" || tunScope.TUN == nil || tunScope.TUN.Phase != privileged.PhaseActive {
		t.Fatalf("status %+v", st)
	}
	if err := e.StopTUN("machine/tun"); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.TUNState(); got.Phase != privileged.PhaseOff || pf.loaded() != "" {
		t.Fatalf("after stop %+v, anchor %q", got, pf.loaded())
	}
	st, _ = e.Status()
	for _, s := range st.Scopes {
		if s.TUN != nil || s.Applied == "tun" {
			t.Fatalf("status after stop %+v", s)
		}
	}
}

// The status carries the capture's phase whether or not anyone holds a scope
// (§4): a broker recovering a capture for a session that has not come back yet
// holds no lease for it, and is not off. Over the wire it carries no secret.
func TestStatusCarriesTheTUNPhaseWithoutAScope(t *testing.T) {
	e, _ := withTUN(t)
	st, err := e.Status()
	if err != nil || st.TUN == nil || st.TUN.Phase != privileged.PhaseOff {
		t.Fatalf("status with no capture %+v %v", st, err)
	}
	_ = e.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"})
	if _, err := e.StartTUN("machine/tun", "s-1", tunSpec); err != nil {
		t.Fatal(err)
	}
	cConn, sConn := net.Pipe()
	go func() { _ = privileged.NewBroker(e).Serve(sConn) }()
	t.Cleanup(func() { _ = cConn.Close() })
	// A connection that leases nothing reads it, without the credentials.
	got, err := privileged.NewClient(cConn).Status()
	if err != nil || got.TUN == nil || got.TUN.Phase != privileged.PhaseActive || got.TUN.Gateway != (privileged.Upstream{}) {
		t.Fatalf("status %+v %v", got, err)
	}
	if st, _ := e.Status(); st.TUN.Gateway == (privileged.Upstream{}) {
		t.Fatal("blanking the wire copy blanked the effects' own")
	}
	if st, _ := NewSystemEffects(newFakeSP(), t.TempDir()).Status(); st.TUN != nil {
		t.Fatalf("a broker with no capture reports one: %+v", st.TUN)
	}
}

// §5 "owner EOF": the owner's connection ending gives its tun lease back, and
// that restores the machine.
func TestOwnerEOFRestoresThroughTheBroker(t *testing.T) {
	e, pf := withTUN(t)
	cConn, sConn := net.Pipe()
	served := make(chan struct{})
	go func() { _ = privileged.NewBroker(e).Serve(sConn); close(served) }()
	cl := privileged.NewClient(cConn)
	if err := cl.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"}); err != nil {
		t.Fatal(err)
	}
	cl.SetSession("s-1")
	if _, err := cl.StartTUN("machine/tun", tunSpec); err != nil {
		t.Fatal(err)
	}
	cConn.Close()
	<-served
	if got, _ := e.TUNState(); got.Phase != privileged.PhaseOff || pf.loaded() != "" {
		t.Fatalf("after EOF %+v, anchor %q", got, pf.loaded())
	}
	if len(pf.released) != 1 || pf.released[0] != "77" {
		t.Fatalf("released %v", pf.released)
	}
}

// §5 "restore fails": the stop is restore_failed with the filter kept, and
// the recover op finishes it.
func TestRecoverFinishesAFailedTUNRestore(t *testing.T) {
	e, pf := withTUN(t)
	_ = e.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"})
	if _, err := e.StartTUN("machine/tun", "s-1", tunSpec); err != nil {
		t.Fatal(err)
	}
	pf.setFlush(errors.New("pf wedged"))
	if err := e.StopTUN("machine/tun"); !errors.Is(err, privileged.ErrRestoreFailed) {
		t.Fatalf("stop: %v", err)
	}
	rep, err := e.Recover()
	if err != nil || len(rep.Conflicts) != 1 || !strings.Contains(rep.Conflicts[0], "pf wedged") {
		t.Fatalf("recover while still wedged: %+v %v", rep, err)
	}
	if pf.loaded() == "" {
		t.Fatal("the filter was not kept")
	}
	pf.setFlush(nil)
	rep, err = e.Recover()
	if err != nil || rep.Transactions != 1 || len(rep.Restored) != 1 || rep.Restored[0] != tunSetting {
		t.Fatalf("recover: %+v %v", rep, err)
	}
	if pf.loaded() != "" {
		t.Fatal("the filter is still loaded")
	}
	// Nothing left: a recovery reports nothing of the capture.
	if rep, _ := e.Recover(); rep.Transactions != 0 {
		t.Fatalf("a second recover: %+v", rep)
	}
}

// Releasing a proxy lease never reaches the capture.
func TestReleasingAProxyScopeLeavesTheCapture(t *testing.T) {
	e, _ := withTUN(t)
	_ = e.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"})
	_ = e.AcquireScope("machine/proxy", privileged.ScopeSpec{Kind: "proxy"})
	if _, err := e.StartTUN("machine/tun", "s-1", tunSpec); err != nil {
		t.Fatal(err)
	}
	_ = e.ReleaseScope("machine/proxy")
	if got, _ := e.TUNState(); got.Phase != privileged.PhaseActive {
		t.Fatalf("state %+v", got)
	}
	_ = e.ReleaseScope("machine/tun")
	if got, _ := e.TUNState(); got.Phase != privileged.PhaseOff {
		t.Fatalf("state %+v", got)
	}
}
