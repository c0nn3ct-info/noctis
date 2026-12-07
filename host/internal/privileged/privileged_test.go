package privileged

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeEffects records what it was asked to do and can be told to fail.
type fakeEffects struct {
	mu         sync.Mutex
	calls      []string
	mutErr     error // returned by ApplyProxy and StartTUN
	acquireErr error
	recoverErr error
	report     RecoveryReport
	status     StatusInfo
	statusErr  error

	// The capture's state, as TUNState and WatchTUN report it. bump advances
	// its generation and wakes any watcher.
	tun       TUNInfo
	tunErr    error
	wake      chan struct{}
	session   string    // the session the last StartTUN was asked for
	watchedTo time.Time // the deadline the last WatchTUN was handed
}

func (f *fakeEffects) rec(s string) { f.mu.Lock(); f.calls = append(f.calls, s); f.mu.Unlock() }
func (f *fakeEffects) count() int   { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

func (f *fakeEffects) AcquireScope(sc string, _ ScopeSpec) error {
	f.rec("acquire:" + sc)
	return f.acquireErr
}
func (f *fakeEffects) ReleaseScope(sc string) error            { f.rec("release:" + sc); return nil }
func (f *fakeEffects) ApplyProxy(sc string, _ ProxySpec) error { f.rec("apply:" + sc); return f.mutErr }
func (f *fakeEffects) RestoreProxy(sc string) error            { f.rec("restore:" + sc); return nil }
func (f *fakeEffects) StartTUN(sc, session string, _ TUNSpec) (TUNInfo, error) {
	f.rec("tun:" + sc)
	f.mu.Lock()
	f.session = session
	info := f.tun
	f.mu.Unlock()
	return info, f.mutErr
}
func (f *fakeEffects) TUNState() (TUNInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tun, f.tunErr
}

// WatchTUN waits for the generation to pass sinceGen, or for the deadline, and
// reports the state either way.
func (f *fakeEffects) WatchTUN(sinceGen uint64, deadline time.Time) (TUNInfo, error) {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for {
		f.mu.Lock()
		f.watchedTo = deadline
		info, err, wake := f.tun, f.tunErr, f.wakeLocked()
		f.mu.Unlock()
		if err != nil || info.Gen > sinceGen {
			return info, err
		}
		select {
		case <-wake:
		case <-timer.C:
			return f.TUNState()
		}
	}
}

func (f *fakeEffects) wakeLocked() chan struct{} {
	if f.wake == nil {
		f.wake = make(chan struct{})
	}
	return f.wake
}

// bump moves the capture to its next generation and wakes the watchers.
func (f *fakeEffects) bump() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tun.Gen++
	close(f.wakeLocked())
	f.wake = nil
}

func (f *fakeEffects) StopTUN(sc string) error     { f.rec("tunstop:" + sc); return nil }
func (f *fakeEffects) Status() (StatusInfo, error) { f.rec("status"); return f.status, f.statusErr }
func (f *fakeEffects) Recover() (RecoveryReport, error) {
	f.rec("recover")
	return f.report, f.recoverErr
}

var (
	validProxy = ProxySpec{HTTPHost: "127.0.0.1", HTTPPort: 1081}
	validTUN   = TUNSpec{Inet4: "172.19.0.1/30", Inet6: "fdfe:dcba:9876::1/126",
		MTU: 9000, Stack: "system", AutoRoute: true, IPv6Policy: "proxy", LANPolicy: "respect-rules",
		Upstream: validUpstream, DNS: "1.1.1.1"}
	validUpstream = Upstream{Port: 41080, User: "u0123456789abcdefABCDEFGHIJKLMNO", Pass: "p0123456789abcdefABCDEFGHIJKLMNO"}
	activeTUN     = TUNInfo{Interface: "utun7", Gen: 1, Phase: PhaseActive,
		Gateway: Upstream{Port: 41081, User: "gatewayUserAAAAAAAAAAAAAAAAAAAAA", Pass: "gatewayPassBBBBBBBBBBBBBBBBBBBBB"}}
)

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// dial wires a broker and a client over an in-process pipe.
func dial(t *testing.T, eff Effects) *Client {
	t.Helper()
	cConn, sConn := net.Pipe()
	b := NewBroker(eff)
	go b.Serve(sConn)
	t.Cleanup(func() { cConn.Close(); sConn.Close() })
	return NewClient(cConn)
}

func TestRoundTripHappyPath(t *testing.T) {
	f := &fakeEffects{status: StatusInfo{Scopes: []ScopeStatus{{Scope: "m", Kind: "tun", Applied: "proxy"}}}}
	cl := dial(t, f)
	if err := cl.AcquireScope("m", ScopeSpec{Kind: "tun"}); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := cl.ApplyProxy("m", validProxy); err != nil {
		t.Fatalf("apply: %v", err)
	}
	info, err := cl.Status()
	if err != nil || len(info.Scopes) != 1 || info.Scopes[0].Scope != "m" || info.Scopes[0].Applied != "proxy" {
		t.Fatalf("status = %+v (%v)", info, err)
	}
	if err := cl.RestoreProxy("m"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	cl.SetSession("s-1")
	if _, err := cl.StartTUN("m", validTUN); err != nil {
		t.Fatalf("tun: %v", err)
	}
	if err := cl.StopTUN("m"); err != nil {
		t.Fatalf("tunstop: %v", err)
	}
	if _, err := cl.Recover(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if err := cl.ReleaseScope("m"); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func TestUnsupportedRefusesMutations(t *testing.T) {
	cl := dial(t, nil) // nil -> Unsupported
	// The lease and reads change nothing, so they succeed.
	if err := cl.AcquireScope("m", ScopeSpec{Kind: "tun"}); err != nil {
		t.Errorf("acquire under Unsupported: %v", err)
	}
	if _, err := cl.Status(); err != nil {
		t.Errorf("status under Unsupported: %v", err)
	}
	// The mutations are refused, cleanly, as unsupported.
	if err := cl.ApplyProxy("m", validProxy); code(err) != CodeUnsupported {
		t.Errorf("apply under Unsupported: %v (code %q)", err, code(err))
	}
	cl.SetSession("s-1")
	if _, err := cl.StartTUN("m", validTUN); code(err) != CodeUnsupported {
		t.Errorf("tun under Unsupported: %v (code %q)", err, code(err))
	}
	// The capture's reads are not built either, and say so rather than
	// reporting a capture that is off.
	if _, err := cl.TUNGateway(); code(err) != CodeUnsupported {
		t.Errorf("gateway under Unsupported: %v", err)
	}
	if _, err := cl.WatchTUN(0, time.Millisecond); code(err) != CodeUnsupported {
		t.Errorf("watch under Unsupported: %v", err)
	}
}

func TestValidationRefusesBadSpecs(t *testing.T) {
	cl := dial(t, &fakeEffects{})
	// A mutation is refused for want of a lease before its spec is even read, so
	// the scope is taken first and the refusals below are the spec's own.
	if err := cl.AcquireScope("m", ScopeSpec{Kind: "proxy"}); err != nil {
		t.Fatal(err)
	}
	if err := cl.ApplyProxy("m", ProxySpec{HTTPHost: "8.8.8.8", HTTPPort: 1081}); code(err) != CodeBadRequest {
		t.Errorf("non-loopback proxy: code %q", code(err))
	}
	cl.SetSession("s-1")
	if _, err := cl.StartTUN("m", TUNSpec{Inet4: "not-a-cidr"}); code(err) != CodeBadRequest {
		t.Errorf("bad tun spec: code %q", code(err))
	}
	if err := cl.AcquireScope("m", ScopeSpec{Kind: "nonsense"}); code(err) != CodeBadRequest {
		t.Errorf("bad scope kind: code %q", code(err))
	}
}

func TestFrameRoundTripAndLimits(t *testing.T) {
	var buf strings.Builder
	// A plain round trip through the framing.
	if err := writeFrame(&buf, Request{Version: 1, ID: "r1", Op: OpStatus}); err != nil {
		t.Fatal(err)
	}
	var got Request
	if err := readFrame(strings.NewReader(buf.String()), &got); err != nil || got.ID != "r1" {
		t.Fatalf("round trip = %+v (%v)", got, err)
	}
	// A header claiming more than the cap is refused before the body is read.
	over := string([]byte{0xff, 0xff, 0xff, 0xff}) // ~4 GiB
	if err := readFrame(strings.NewReader(over), &got); err == nil {
		t.Error("an over-cap frame was accepted")
	}
	// JSON nested past the depth limit is refused.
	deep := "[" + strings.Repeat("[", MaxDepth+2)
	if err := checkDepth([]byte(deep)); err == nil {
		t.Error("over-deep json passed the depth check")
	}
	if err := checkDepth([]byte(`{"a":[1,2,3]}`)); err != nil {
		t.Errorf("shallow json failed the depth check: %v", err)
	}
}

func TestBrokerGuards(t *testing.T) {
	f := &fakeEffects{}
	b := NewBroker(f)
	b.leases["m"] = 1 // a mutation runs only under its own owner's lease
	spec := mustJSON(t, validProxy)

	// A request in the wrong protocol version is refused.
	if r := b.handle(Request{Version: 99, ID: "a", Op: OpProxyApply}, 1); r[0].Error.Code != CodeBadVersion {
		t.Errorf("bad version: %+v", r[0].Error)
	}
	// An unknown op is refused.
	if r := b.handle(Request{Version: 1, ID: "a", Op: "nope"}, 1); r[0].Error.Code != CodeUnknownOp {
		t.Errorf("unknown op: %+v", r[0].Error)
	}
	// A mutation while the scope is busy is refused without touching effects.
	b.busy["m"] = true
	if r := b.handle(Request{Version: 1, ID: "a", Scope: "m", Op: OpProxyApply, Spec: spec}, 1); r[0].Error.Code != CodeScopeBusy {
		t.Errorf("busy scope: %+v", r[0].Error)
	}
	delete(b.busy, "m")

	// The same mutation twice runs the effect once: the retry is served from the
	// idempotency cache.
	req := Request{Version: 1, ID: "same", Scope: "m", Op: OpProxyApply, Spec: spec}
	first := b.handle(req, 1)
	if len(first) != 2 || first[1].Phase != PhaseCompleted {
		t.Fatalf("first apply: %+v", first)
	}
	second := b.handle(req, 1)
	if len(second) != 1 || second[0].Phase != PhaseCompleted {
		t.Fatalf("retry not served from cache: %+v", second)
	}
	if f.count() != 1 {
		t.Errorf("effect ran %d times for a retried request, want 1", f.count())
	}
}

func TestMutationFailureRollsBack(t *testing.T) {
	f := &fakeEffects{mutErr: errors.New("adapter fell over")}
	cl := dial(t, f)
	if err := cl.AcquireScope("m", ScopeSpec{Kind: "proxy"}); err != nil {
		t.Fatal(err)
	}
	err := cl.ApplyProxy("m", validProxy)
	// A non-unsupported failure is reported as rolled back, and the client sees
	// the failure rather than a false success.
	if err == nil {
		t.Fatal("a failed mutation returned no error")
	}
	if code(err) != CodeInternal {
		t.Errorf("failure code = %q, want internal", code(err))
	}
}

// A teardown that could not finish is not a rollback: it is reported with its
// own code and an error phase, so a client does not read the machine as put
// back.
func TestRestoreFailedIsNotARollback(t *testing.T) {
	b := NewBroker(&fakeEffects{mutErr: fmt.Errorf("%w: pf wedged", ErrRestoreFailed)})
	own := owner(1)
	b.leases["m"] = own
	resps := b.handle(Request{Version: Version, ID: "r1", Scope: "m", Session: "s-1", Op: OpTUNStart,
		Spec: mustJSON(t, validTUN)}, own)
	last := resps[len(resps)-1]
	if last.Phase != PhaseError || last.Error == nil || last.Error.Code != CodeRestoreFailed ||
		!strings.Contains(last.Error.Message, "pf wedged") {
		t.Fatalf("terminal %+v %+v", last, last.Error)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestUnsupportedEffectsDirect(t *testing.T) {
	u := Unsupported{}
	_, recErr := u.Recover()
	for _, err := range []error{u.AcquireScope("m", ScopeSpec{}), u.ReleaseScope("m"), recErr} {
		if err != nil {
			t.Errorf("a no-op effect errored: %v", err)
		}
	}
	if _, err := u.Status(); err != nil {
		t.Errorf("status errored: %v", err)
	}
	_, startErr := u.StartTUN("m", "s", TUNSpec{})
	_, stateErr := u.TUNState()
	_, watchErr := u.WatchTUN(0, time.Now())
	for _, err := range []error{u.ApplyProxy("m", ProxySpec{}), u.RestoreProxy("m"), u.StopTUN("m"), startErr, stateErr, watchErr} {
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("a mutation was not refused as unsupported: %v", err)
		}
	}
}

func TestClientGeneration(t *testing.T) {
	cl := NewClient(nil)
	if cl.Generation() != 1 {
		t.Errorf("start generation = %d, want 1", cl.Generation())
	}
	if cl.NewGeneration() != 2 || cl.Generation() != 2 {
		t.Errorf("advanced generation = %d, want 2", cl.Generation())
	}
}

func TestErrorString(t *testing.T) {
	if got := (&Error{Code: "x", Message: "m"}).Error(); got != "x: m" {
		t.Errorf("with message = %q", got)
	}
	if got := (&Error{Code: "y"}).Error(); got != "y" {
		t.Errorf("code only = %q", got)
	}
	var nilErr *Error
	if nilErr.Error() != "" {
		t.Errorf("nil error = %q", nilErr.Error())
	}
}

func TestSpecValidation(t *testing.T) {
	if err := (ScopeSpec{Kind: "proxy"}).Validate(); err != nil {
		t.Errorf("valid scope: %v", err)
	}
	if err := (ScopeSpec{Kind: "x"}).Validate(); err == nil {
		t.Error("bad scope kind accepted")
	}
	if err := validProxy.Validate(); err != nil {
		t.Errorf("valid proxy: %v", err)
	}
	for _, bad := range []ProxySpec{
		{HTTPHost: "8.8.8.8", HTTPPort: 1080},
		{HTTPHost: "127.0.0.1", HTTPPort: 0},
		{HTTPHost: "127.0.0.1", HTTPPort: 70000},
	} {
		if bad.Validate() == nil {
			t.Errorf("bad proxy accepted: %+v", bad)
		}
	}
	if err := validTUN.Validate(); err != nil {
		t.Errorf("valid tun: %v", err)
	}
}

// A TUN spec is the session's upstream and the capture's addresses and policy;
// every field is re-checked by the broker, which never trusts the client.
func TestTUNSpecValidate(t *testing.T) {
	if err := validTUN.Validate(); err != nil {
		t.Fatalf("valid tun: %v", err)
	}
	with := func(edit func(*TUNSpec)) TUNSpec { s := validTUN; edit(&s); return s }
	for name, bad := range map[string]TUNSpec{
		"bad inet4":           with(func(s *TUNSpec) { s.Inet4 = "nope" }),
		"bad inet6":           with(func(s *TUNSpec) { s.Inet6 = "nope" }),
		"small mtu":           with(func(s *TUNSpec) { s.MTU = 10 }),
		"big mtu":             with(func(s *TUNSpec) { s.MTU = 70000 }),
		"bad stack":           with(func(s *TUNSpec) { s.Stack = "weird" }),
		"bad ipv6 policy":     with(func(s *TUNSpec) { s.IPv6Policy = "x" }),
		"bad lan policy":      with(func(s *TUNSpec) { s.LANPolicy = "x" }),
		"upstream port 0":     with(func(s *TUNSpec) { s.Upstream.Port = 0 }),
		"upstream port 70000": with(func(s *TUNSpec) { s.Upstream.Port = 70000 }),
		"short user":          with(func(s *TUNSpec) { s.Upstream.User = "short" }),
		"short pass":          with(func(s *TUNSpec) { s.Upstream.Pass = "abc123" }),
		"long pass":           with(func(s *TUNSpec) { s.Upstream.Pass = strings.Repeat("a", 65) }),
		"pass not alnum":      with(func(s *TUNSpec) { s.Upstream.Pass = "0123456789abcdef:" }),
		"user not alnum":      with(func(s *TUNSpec) { s.Upstream.User = "0123456789abcdé" }),
		"dns hostname":        with(func(s *TUNSpec) { s.DNS = "localhost" }),
		"dns missing":         with(func(s *TUNSpec) { s.DNS = "" }),
	} {
		if bad.Validate() == nil {
			t.Errorf("%s accepted: %+v", name, bad)
		}
	}
	// The edges of the credential length are inside the rule.
	for _, ok := range []TUNSpec{
		with(func(s *TUNSpec) { s.Upstream.User = strings.Repeat("a", 16); s.Upstream.Pass = strings.Repeat("Z", 64) }),
		with(func(s *TUNSpec) { s.Inet6 = ""; s.DNS = "2606:4700:4700::1111"; s.Upstream.Port = 65535 }),
	} {
		if err := ok.Validate(); err != nil {
			t.Errorf("an edge spec was refused: %v (%+v)", err, ok)
		}
	}
}

// tun.start carries the session the capture is for, and hands back what the
// broker brought up.
func TestTUNStartCarriesSession(t *testing.T) {
	f := &fakeEffects{tun: activeTUN}
	cl := dial(t, f)
	if err := cl.AcquireScope("m", ScopeSpec{Kind: "tun"}); err != nil {
		t.Fatal(err)
	}
	// A start for no session is not one the broker can file, so it is refused
	// before the machine is touched.
	if _, err := cl.StartTUN("m", validTUN); code(err) != CodeBadRequest {
		t.Errorf("a start with no session: %v", err)
	}
	for _, bad := range []string{"bad session/id", strings.Repeat("a", 65)} {
		cl.SetSession(bad)
		if _, err := cl.StartTUN("m", validTUN); code(err) != CodeBadRequest {
			t.Errorf("a start with session %q: %v", bad, err)
		}
	}
	if f.count() != 1 { // the lease alone
		t.Errorf("a refused start reached the effects: %v", f.calls)
	}
	cl.SetSession("0f4e-session")
	info, err := cl.StartTUN("m", validTUN)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if info != activeTUN {
		t.Errorf("start returned %+v, want %+v", info, activeTUN)
	}
	if f.session != "0f4e-session" {
		t.Errorf("the effects were handed session %q", f.session)
	}
}

// A failed start is rolled back, and a malformed answer is the client's error,
// not a zero value read as success.
func TestTUNStartFailures(t *testing.T) {
	cl := dial(t, &fakeEffects{mutErr: errors.New("utun refused")})
	_ = cl.AcquireScope("m", ScopeSpec{Kind: "tun"})
	cl.SetSession("s-1")
	if _, err := cl.StartTUN("m", validTUN); code(err) != CodeInternal {
		t.Errorf("failed start: %v", err)
	}
	bad := json.RawMessage(`"not an info"`)
	for name, call := range map[string]func(*Client) error{
		"start":   func(c *Client) error { _, err := c.StartTUN("m", validTUN); return err },
		"gateway": func(c *Client) error { _, err := c.TUNGateway(); return err },
		"watch":   func(c *Client) error { _, err := c.WatchTUN(0, time.Second); return err },
	} {
		c := NewClient(&scriptConn{frames(t, Response{ID: "r1", Generation: 1, Phase: PhaseCompleted, Body: bad})})
		if err := call(c); err == nil {
			t.Errorf("%s accepted a malformed body", name)
		}
	}
}

// tun.watch returns as soon as the generation passes the caller's, and at the
// deadline returns the state as it stands.
func TestTUNWatchWakesOnGen(t *testing.T) {
	f := &fakeEffects{tun: activeTUN} // gen 1
	cl := dial(t, f)
	go func() {
		time.Sleep(20 * time.Millisecond)
		f.bump()
	}()
	start := time.Now()
	info, err := cl.WatchTUN(1, 5*time.Second)
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	if info.Gen != 2 || info.Phase != PhaseActive {
		t.Errorf("woken watch = %+v", info)
	}
	if time.Since(start) > 4*time.Second {
		t.Error("the watch waited out its deadline instead of waking on the change")
	}
	// Nothing changes: the watch ends at its deadline with the current state.
	info, err = cl.WatchTUN(2, 30*time.Millisecond)
	if err != nil || info.Gen != 2 {
		t.Errorf("watch at deadline = %+v (%v)", info, err)
	}
	// A caller already behind returns at once.
	if info, err := cl.WatchTUN(0, 5*time.Second); err != nil || info.Gen != 2 {
		t.Errorf("watch from behind = %+v (%v)", info, err)
	}
	// An effect failure is the watch's error.
	f.mu.Lock()
	f.tunErr = errors.New("journal unreadable")
	f.mu.Unlock()
	if _, err := cl.WatchTUN(0, time.Second); code(err) != CodeInternal {
		t.Errorf("failing watch: %v", err)
	}
}

// The watch's deadline is the request's own, capped, with none meaning the cap.
func TestTUNWatchDeadline(t *testing.T) {
	f := &fakeEffects{tun: activeTUN}
	b := NewBroker(f)
	spec := mustJSON(t, WatchSpec{SinceGen: 0})
	for _, tc := range []struct {
		ms   int64
		want time.Duration
	}{{0, MaxWatch}, {-5, MaxWatch}, {250, 250 * time.Millisecond}, {120_000, MaxWatch}} {
		before := time.Now()
		r := b.handle(Request{Version: 1, ID: "w", DeadlineMs: tc.ms, Op: OpTUNWatch, Spec: spec}, 1)
		if len(r) != 1 || r[0].Phase != PhaseCompleted {
			t.Fatalf("watch %d ms: %+v", tc.ms, r)
		}
		got := f.watchedTo.Sub(before)
		if got < tc.want || got > tc.want+time.Second {
			t.Errorf("deadline for %d ms = %v, want %v", tc.ms, got, tc.want)
		}
	}
	if MaxWatch != 30*time.Second {
		t.Errorf("MaxWatch = %v", MaxWatch)
	}
	// A watch with no spec, or a malformed one, is a bad request.
	for _, raw := range []json.RawMessage{nil, json.RawMessage("{oops")} {
		if r := b.handle(Request{Version: 1, ID: "w", Op: OpTUNWatch, Spec: raw}, 1); r[0].Error == nil || r[0].Error.Code != CodeBadRequest {
			t.Errorf("watch with spec %q: %+v", raw, r[0])
		}
	}
	// The client asks for the wait it was given, and for the cap when given
	// none.
	for wait, want := range map[time.Duration]int64{2 * time.Second: 2000, 0: 0} {
		var sent bytes.Buffer
		c := NewClient(&recordConn{w: &sent, r: frames(t, Response{ID: "r1", Generation: 1, Phase: PhaseCompleted, Body: mustJSON(t, activeTUN)})})
		if _, err := c.WatchTUN(4, wait); err != nil {
			t.Fatal(err)
		}
		var req Request
		if err := readFrame(&sent, &req); err != nil {
			t.Fatal(err)
		}
		if req.DeadlineMs != want || string(req.Spec) != `{"sinceGen":4}` {
			t.Errorf("watch(%v) sent deadline %d spec %s", wait, req.DeadlineMs, req.Spec)
		}
	}
}

// recordConn keeps what a client wrote and reads from a preset script.
type recordConn struct {
	w io.Writer
	r io.Reader
}

func (c *recordConn) Write(p []byte) (int, error) { return c.w.Write(p) }
func (c *recordConn) Read(p []byte) (int, error)  { return c.r.Read(p) }

// The capture's reads are reads: a mutation in flight on the scope does not
// hold them up, and they need no lease.
func TestTUNReadsTakeNoMutationSlot(t *testing.T) {
	f := &fakeEffects{tun: activeTUN}
	b := NewBroker(f)
	b.busy["m"] = true
	for _, op := range []Op{OpTUNGateway, OpTUNWatch} {
		r := b.handle(Request{Version: 1, ID: string(op), Scope: "m", Op: op, Spec: mustJSON(t, WatchSpec{})}, 2)
		if len(r) != 1 || r[0].Phase != PhaseCompleted {
			t.Errorf("%s under a busy scope: %+v", op, r)
		}
	}
	if !b.busy["m"] {
		t.Error("a read freed a slot it never held")
	}
	if OpTUNGateway.mutating() || OpTUNWatch.mutating() || !OpTUNGateway.known() || !OpTUNWatch.known() {
		t.Error("the TUN reads are misclassified")
	}
}

// tun.gateway says no_tun when the capture is off, and hands the credentials
// out when it is anything else.
func TestTUNGatewayStates(t *testing.T) {
	f := &fakeEffects{tun: TUNInfo{Phase: PhaseOff, Gen: 3}}
	cl := dial(t, f)
	if _, err := cl.TUNGateway(); code(err) != CodeNoTUN {
		t.Errorf("gateway with the capture off: %v", err)
	}
	f.mu.Lock()
	f.tun = TUNInfo{}
	f.mu.Unlock()
	if _, err := cl.TUNGateway(); code(err) != CodeNoTUN {
		t.Errorf("gateway with no state at all: %v", err)
	}
	blocked := activeTUN
	blocked.Phase = PhaseBlocked
	f.mu.Lock()
	f.tun = blocked
	f.mu.Unlock()
	if info, err := cl.TUNGateway(); err != nil || info != blocked {
		t.Errorf("gateway while blocked = %+v (%v)", info, err)
	}
	f.mu.Lock()
	f.tunErr = errors.New("state unreadable")
	f.mu.Unlock()
	if _, err := cl.TUNGateway(); code(err) != CodeInternal {
		t.Errorf("failing gateway: %v", err)
	}
}

// A warning rides in TUNInfo on every read that carries the state: tun.gateway,
// tun.watch and status. It is optional both ways: a broker without it sends none
// and a client that predates it ignores the field, so neither end needs the other
// upgraded first.
func TestTUNInfoWarningCrossesTheWireCompatibly(t *testing.T) {
	warned := activeTUN
	warned.Warning = "the system's DNS was not pointed at the capture"
	f := &fakeEffects{tun: warned}
	cl := dial(t, f)
	if info, err := cl.TUNGateway(); err != nil || info != warned {
		t.Fatalf("gateway = %+v (%v)", info, err)
	}
	if info, err := cl.WatchTUN(0, time.Second); err != nil || info.Warning != warned.Warning {
		t.Fatalf("watch = %+v (%v)", info, err)
	}
	st := withoutSecrets(StatusInfo{TUN: &warned})
	if st.TUN.Warning != warned.Warning || st.TUN.Gateway != (Upstream{}) {
		t.Fatalf("status = %+v", st.TUN)
	}
	// Absent when empty, so an older client sees the bytes it always did.
	b, err := json.Marshal(TUNInfo{Phase: PhaseActive})
	if err != nil || strings.Contains(string(b), "warning") {
		t.Fatalf("an empty warning is on the wire: %s (%v)", b, err)
	}
	// And a state from a broker that has none decodes with none.
	var old TUNInfo
	if err := json.Unmarshal([]byte(`{"interface":"utun7","gen":4,"phase":"active"}`), &old); err != nil || old.Warning != "" || old.Phase != PhaseActive {
		t.Fatalf("an older state: %+v (%v)", old, err)
	}
}

// Status is readable by anyone authorised and carries no secrets, so the
// broker blanks the gateway's credentials even when the effects report them.
func TestStatusHidesGatewaySecret(t *testing.T) {
	tun := activeTUN
	top := activeTUN
	f := &fakeEffects{status: StatusInfo{Scopes: []ScopeStatus{
		{Scope: "machine/tun", Kind: "tun", Applied: "tun", TUN: &tun},
		{Scope: "machine/proxy", Kind: "proxy", Applied: "proxy"},
	}, TUN: &top}}
	cl := dial(t, f)
	info, err := cl.Status()
	if err != nil || len(info.Scopes) != 2 {
		t.Fatalf("status = %+v (%v)", info, err)
	}
	// The phase on its own, scope or not, is blanked the same way.
	if info.TUN == nil || info.TUN.Phase != PhaseActive || info.TUN.Gateway != (Upstream{}) || top.Gateway.Pass == "" {
		t.Fatalf("status TUN = %+v", info.TUN)
	}
	got := info.Scopes[0].TUN
	if got == nil || got.Phase != PhaseActive || got.Gen != 1 || got.Interface != "utun7" {
		t.Fatalf("status lost the TUN phase: %+v", got)
	}
	if got.Gateway != (Upstream{}) {
		t.Errorf("status carried the gateway: %+v", got.Gateway)
	}
	if info.Scopes[1].TUN != nil {
		t.Errorf("a proxy scope grew a TUN: %+v", info.Scopes[1].TUN)
	}
	// The effects' own record is untouched: the blanking is the wire's, not a
	// write into the effects' state.
	if tun.Gateway.Pass == "" {
		t.Error("the status blanked the effects' own record")
	}
	raw, _ := json.Marshal(info)
	if strings.Contains(string(raw), "gateway") {
		t.Errorf("status json mentions a gateway: %s", raw)
	}
}

func TestTUNWireNames(t *testing.T) {
	for p, want := range map[TUNPhase]string{PhaseOff: "off", PhasePreparing: "preparing",
		PhaseActive: "active", PhaseBlocked: "blocked", PhaseRecovering: "recovering"} {
		if string(p) != want {
			t.Errorf("phase %q, want %q", p, want)
		}
	}
	if CodeNoTUN != "no_tun" || OpTUNGateway != "tun.gateway" || OpTUNWatch != "tun.watch" {
		t.Error("the wire names drifted")
	}
}

func TestReadOrLeaseErrorPaths(t *testing.T) {
	// A non-mutating effect that fails is reported as internal; one that is
	// unsupported is reported as such.
	cl := dial(t, &fakeEffects{acquireErr: errors.New("no lease")})
	if err := cl.AcquireScope("m", ScopeSpec{Kind: "tun"}); code(err) != CodeInternal {
		t.Errorf("acquire failure code = %q", code(err))
	}
	cl = dial(t, &fakeEffects{recoverErr: errors.New("no recover")})
	if _, err := cl.Recover(); code(err) != CodeInternal {
		t.Errorf("recover failure code = %q", code(err))
	}
	cl = dial(t, &fakeEffects{statusErr: ErrUnsupported})
	if _, err := cl.Status(); code(err) != CodeUnsupported {
		t.Errorf("status unsupported code = %q", code(err))
	}
}

func TestMutationMissingSpec(t *testing.T) {
	b := NewBroker(&fakeEffects{})
	b.leases["m"] = 1
	r := b.handle(Request{Version: 1, ID: "x", Scope: "m", Op: OpProxyApply}, 1) // no spec
	if len(r) != 2 || r[1].Phase != PhaseError || r[1].Error.Code != CodeBadRequest {
		t.Errorf("missing spec: %+v", r)
	}
}

func TestFrameWriteOversize(t *testing.T) {
	huge := json.RawMessage(`"` + strings.Repeat("a", MaxMessage) + `"`)
	var buf strings.Builder
	if err := writeFrame(&buf, Request{Version: 1, ID: "x", Op: OpStatus, Spec: huge}); err == nil {
		t.Error("an over-cap message was written")
	}
}

func TestReadFrameShort(t *testing.T) {
	// An empty reader is a clean end.
	if err := readFrame(strings.NewReader(""), &Request{}); err == nil {
		t.Error("empty reader did not error")
	}
	// A header that promises a body the reader cannot supply is a short read.
	hdr := string([]byte{0, 0, 0, 8}) + "ab" // 8 promised, 2 given
	if err := readFrame(strings.NewReader(hdr), &Request{}); err == nil {
		t.Error("a truncated body was accepted")
	}
}

// A watch on a socket gives up on a broker that has stopped answering: the
// read is bounded at the wait plus watchSlack, so a watcher notices a hung
// broker instead of waiting on it forever. The bound is lifted after the
// watch, so a later call on the same connection is not cut short by it.
func TestWatchTUNReadDeadline(t *testing.T) {
	prev := watchSlack
	watchSlack = 50 * time.Millisecond
	t.Cleanup(func() { watchSlack = prev })

	c, s := net.Pipe()
	t.Cleanup(func() { c.Close(); s.Close() })
	go func() { // a broker that reads every request and answers none
		for {
			var req Request
			if err := readFrame(s, &req); err != nil {
				return
			}
		}
	}()
	cl := NewClient(c)
	start := time.Now()
	_, err := cl.WatchTUN(0, 10*time.Millisecond)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a hung broker: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the watch gave up after %v", took)
	}

	// The deadline does not outlive the watch: a later call that is answered
	// only after the watch's bound has passed still succeeds.
	cl2Conn, s2 := net.Pipe()
	t.Cleanup(func() { cl2Conn.Close(); s2.Close() })
	cl2 := NewClient(cl2Conn)
	go func() {
		for i := 0; ; i++ {
			var req Request
			if err := readFrame(s2, &req); err != nil {
				return
			}
			if i > 0 {
				time.Sleep(200 * time.Millisecond) // past the watch's 60ms bound
			}
			body := mustJSON(t, activeTUN)
			_ = writeFrame(s2, Response{ID: req.ID, Generation: req.Generation, Phase: PhaseCompleted, Body: body})
		}
	}()
	if _, err := cl2.WatchTUN(0, 10*time.Millisecond); err != nil {
		t.Fatalf("an answered watch: %v", err)
	}
	if _, err := cl2.Status(); err != nil {
		t.Errorf("a slow call after the watch: %v", err)
	}
}

// The first read a watcher makes is bounded too: a broker that takes a
// TUNGateway and never answers is a timeout after watchSlack, not a watch
// that never starts.
func TestTUNGatewayReadDeadline(t *testing.T) {
	prev := watchSlack
	watchSlack = 50 * time.Millisecond
	t.Cleanup(func() { watchSlack = prev })
	c, s := net.Pipe()
	t.Cleanup(func() { c.Close(); s.Close() })
	go func() { // reads every request, answers none
		for {
			var req Request
			if err := readFrame(s, &req); err != nil {
				return
			}
		}
	}()
	start := time.Now()
	if _, err := NewClient(c).TUNGateway(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a hung broker: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the read gave up after %v", took)
	}
}

// tun.start and tun.stop on a lease are bounded too, by tunOpBudget: room for
// the broker's readiness wait and its pfctl calls, not for a broker that has
// hung. A call that gave up leaves the connection mid-frame, so the client
// marks it dead and every later call fails at once, without a write — which is
// what tells the session to take its lease to a fresh connection.
func TestTUNOpsReadDeadline(t *testing.T) {
	prev := tunOpBudget
	tunOpBudget = 50 * time.Millisecond
	t.Cleanup(func() { tunOpBudget = prev })
	for name, call := range map[string]func(*Client) error{
		"start": func(cl *Client) error { _, err := cl.StartTUN("machine/tun", TUNSpec{}); return err },
		"stop":  func(cl *Client) error { return cl.StopTUN("machine/tun") },
	} {
		t.Run(name, func(t *testing.T) {
			c, s := net.Pipe()
			t.Cleanup(func() { c.Close(); s.Close() })
			var mu sync.Mutex
			seen := 0
			go func() { // reads every request, answers none
				for {
					var req Request
					if err := readFrame(s, &req); err != nil {
						return
					}
					mu.Lock()
					seen++
					mu.Unlock()
				}
			}()
			cl := NewClient(c)
			start := time.Now()
			if err := call(cl); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("a hung broker: %v", err)
			}
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("the call gave up after %v", took)
			}
			if _, err := cl.Status(); err == nil || !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("a call after the timeout: %v", err)
			}
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			defer mu.Unlock()
			if seen != 1 {
				t.Errorf("the dead connection was written to again: %d requests", seen)
			}
		})
	}
}

// A connection that cannot take a deadline is watched as before.
func TestWatchTUNWithoutADeadline(t *testing.T) {
	var sent bytes.Buffer
	c := NewClient(&recordConn{w: &sent, r: frames(t, Response{ID: "r1", Generation: 1, Phase: PhaseCompleted, Body: mustJSON(t, activeTUN)})})
	if _, err := c.WatchTUN(0, time.Hour); err != nil {
		t.Fatal(err)
	}
}

func TestClientWriteError(t *testing.T) {
	c, s := net.Pipe()
	c.Close()
	s.Close()
	cl := NewClient(c)
	if _, err := cl.Status(); err == nil {
		t.Error("a call over a closed connection returned no error")
	}
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("write refused") }

func TestBrokerDecodeErrors(t *testing.T) {
	b := NewBroker(&fakeEffects{})
	b.leases["m"] = 1
	bad := json.RawMessage("{not json")
	// A malformed spec is a bad request, for a lease, a proxy op and a tun op.
	if r := b.handle(Request{Version: 1, ID: "a", Scope: "m", Op: OpScopeAcquire, Spec: bad}, 1); r[0].Error == nil || r[0].Error.Code != CodeBadRequest {
		t.Errorf("acquire bad spec: %+v", r[0])
	}
	if r := b.handle(Request{Version: 1, ID: "b", Scope: "m", Session: "s", Op: OpTUNStart, Spec: bad}, 1); r[1].Error == nil || r[1].Error.Code != CodeBadRequest {
		t.Errorf("tun bad spec: %+v", r)
	}
	// A tun spec that parses but does not validate is a bad request too.
	tunBad := mustJSON(t, TUNSpec{Inet4: "nope"})
	if r := b.handle(Request{Version: 1, ID: "c", Scope: "m", Session: "s", Op: OpTUNStart, Spec: tunBad}, 1); r[1].Error == nil || r[1].Error.Code != CodeBadRequest {
		t.Errorf("tun invalid spec: %+v", r)
	}
}

func TestFrameMoreLimits(t *testing.T) {
	// A write whose transport refuses is surfaced.
	if err := writeFrame(errWriter{}, Request{Version: 1, ID: "x", Op: OpStatus}); err == nil {
		t.Error("a refused write returned no error")
	}
	// A frame whose body is over-deep is refused after the header is read.
	body := strings.Repeat("[", MaxDepth+2)
	frame := string([]byte{0, 0, 0, byte(len(body))}) + body
	if err := readFrame(strings.NewReader(frame), &Request{}); err == nil {
		t.Error("an over-deep frame body was accepted")
	}
	// Invalid JSON fails the depth scan rather than passing it.
	if err := checkDepth([]byte("{oops")); err == nil {
		t.Error("invalid json passed the depth scan")
	}
}

// scriptConn discards writes and reads from a preset script of frames, so a
// client's read side can be driven without a live broker.
type scriptConn struct{ r io.Reader }

func (c *scriptConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *scriptConn) Read(p []byte) (int, error)  { return c.r.Read(p) }

func frames(t *testing.T, vs ...any) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	for _, v := range vs {
		if err := writeFrame(&buf, v); err != nil {
			t.Fatal(err)
		}
	}
	return &buf
}

func TestClientReadPaths(t *testing.T) {
	// A response for another id (or generation) is skipped; the matching one is
	// read.
	cl := NewClient(&scriptConn{frames(t,
		Response{ID: "nope", Generation: 1, Phase: PhaseCompleted},
		Response{ID: "r1", Generation: 1, Phase: PhaseCompleted, Body: mustJSON(t, StatusInfo{})})})
	if _, err := cl.Status(); err != nil {
		t.Errorf("skip-then-match: %v", err)
	}
	// A body that is not a StatusInfo surfaces as an error.
	cl = NewClient(&scriptConn{frames(t,
		Response{ID: "r1", Generation: 1, Phase: PhaseCompleted, Body: json.RawMessage(`"not a struct"`)})})
	if _, err := cl.Status(); err == nil {
		t.Error("a malformed status body was accepted")
	}
	// A read that ends before any answer is an error, not a hang.
	cl = NewClient(&scriptConn{bytes.NewReader(nil)})
	if _, err := cl.Status(); err == nil {
		t.Error("an empty script returned no error")
	}
}

type failSecondWriter struct{ n int }

func (w *failSecondWriter) Write(p []byte) (int, error) {
	w.n++
	if w.n >= 2 {
		return 0, errors.New("second write refused")
	}
	return len(p), nil
}

func TestFrameWritePayloadError(t *testing.T) {
	if err := writeFrame(&failSecondWriter{}, Request{Version: 1, ID: "x", Op: OpStatus}); err == nil {
		t.Error("a failed payload write returned no error")
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error)    { return 0, errors.New("read refused") }
func (errReader) Write(p []byte) (int, error) { return len(p), nil }

func TestServeErrorPaths(t *testing.T) {
	// A non-EOF read error ends Serve with that error.
	if err := NewBroker(&fakeEffects{}).Serve(errReader{}); err == nil {
		t.Error("a read error did not end Serve")
	}
	// A write that fails after a request was read also ends Serve.
	req := frames(t, Request{Version: 1, ID: "x", Op: OpStatus})
	conn := &writeFailConn{r: req}
	if err := NewBroker(&fakeEffects{}).Serve(conn); err == nil {
		t.Error("a write error did not end Serve")
	}
}

// writeFailConn serves one request frame then fails every write.
type writeFailConn struct{ r io.Reader }

func (c *writeFailConn) Read(p []byte) (int, error) { return c.r.Read(p) }
func (c *writeFailConn) Write([]byte) (int, error)  { return 0, errors.New("write refused") }

func TestBrokerUnreachableDefaults(t *testing.T) {
	b := NewBroker(&fakeEffects{})
	// The dispatchers are only entered after the op class is known; calling one
	// with the wrong class hits its defensive default rather than acting.
	if r := b.runMutation(Request{Version: 1, ID: "x", Op: OpStatus}); r.Error == nil {
		t.Error("runMutation default did not error")
	}
	if r := b.runReadOrLease(Request{Version: 1, ID: "x", Op: OpProxyApply}, 1); r.Error == nil {
		t.Error("runReadOrLease default did not error")
	}
}

// The service names its version and build in a status, and a status from a
// broker that predates them decodes with neither.
func TestStatusCarriesTheBrokersIdentity(t *testing.T) {
	f := &fakeEffects{status: StatusInfo{BrokerVersion: "1.7.0", BrokerBuild: "ba7816bf8f01"}}
	info, err := dial(t, f).Status()
	if err != nil || info.BrokerVersion != "1.7.0" || info.BrokerBuild != "ba7816bf8f01" {
		t.Fatalf("status = %+v (%v)", info, err)
	}
	b, _ := json.Marshal(StatusInfo{})
	if strings.Contains(string(b), "broker") {
		t.Errorf("an empty identity is on the wire: %s", b)
	}
}

func TestCaptureStackPerOS(t *testing.T) {
	for goos, want := range map[string]string{"linux": "gvisor", "darwin": "system", "windows": "gvisor"} {
		if got := CaptureStack(goos); got != want {
			t.Errorf("CaptureStack(%q) = %q, want %q", goos, got, want)
		}
	}
}

func TestDrainIsAdminOnlyAndGuardsLeasesUntilDisconnect(t *testing.T) {
	b := NewBroker(&fakeEffects{})
	drain := Request{Version: Version, Op: "service.drain"}
	acquire := Request{Version: Version, Scope: "machine", Op: OpScopeAcquire,
		Spec: mustJSON(t, ScopeSpec{Kind: "tun"})}
	if r := b.handle(drain, 2)[0]; r.Error == nil || r.Error.Code != CodeDenied {
		t.Fatalf("unprivileged drain: %+v", r)
	}
	if r := b.handle(acquire, 2)[0]; r.Error != nil {
		t.Fatal(r.Error)
	}
	if r := b.drain(drain, 1, true); r.Error == nil {
		t.Fatal("drained with a live lease")
	}
	b.releaseOwner(2)
	if r := b.drain(drain, 1, true); r.Error != nil {
		t.Fatal(r.Error)
	}
	if r := b.handle(acquire, 2)[0]; r.Error == nil {
		t.Fatal("lease granted while draining")
	}
	b.releaseOwner(1)
	if r := b.handle(acquire, 2)[0]; r.Error != nil {
		t.Fatalf("installer disconnected but broker still drains: %v", r.Error)
	}
}

// A startup recovery still pending refuses the drain, in its own words, and
// whatever phase it shows (review F6 4): persistent filters may still block
// the network, and the retry runs independently of the drain. The refusal
// leaves no hold behind.
func TestDrainRefusesAPendingRecovery(t *testing.T) {
	for _, phase := range []TUNPhase{PhaseRecovering, PhaseBlocked, PhaseOff} {
		eff := &fakeEffects{status: StatusInfo{TUN: &TUNInfo{Phase: phase, Pending: true}}}
		b := NewBroker(eff)
		drain := Request{Version: Version, Op: "service.drain"}
		r := b.drain(drain, 1, true)
		if r.Error == nil || r.Error.Code != CodeScopeBusy || r.Error.Message != "the broker is still recovering the filter" {
			t.Fatalf("%s: drain during a pending recovery: %+v", phase, r)
		}
		if b.draining != 0 {
			t.Fatalf("%s: a refused drain kept its hold", phase)
		}
		eff.status = StatusInfo{TUN: &TUNInfo{Phase: PhaseOff}}
		if r := b.drain(drain, 1, true); r.Error != nil {
			t.Fatalf("%s: drain once recovered: %v", phase, r.Error)
		}
	}
}
