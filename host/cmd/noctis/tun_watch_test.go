package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/observe"
	"noctis/internal/privileged"
)

// tunBroker is a privileged component with a capture's state behind it, as the
// real one keeps it: one phase and generation for every connection, a watch
// that waits for the generation to move, an owner whose leaving restores, and
// a restart that kills every connection and comes back recovering the capture
// for its session.
type tunBroker struct {
	mu      sync.Mutex
	phase   privileged.TUNPhase
	gen     uint64
	session string
	owner   *tunBrokerConn
	conns   []*tunBrokerConn
	wake    chan struct{}
	starts  []string // the session id of every tun.start
	specs   []privileged.TUNSpec
}

var cmdGateway = privileged.Upstream{Port: 40999, User: "gwuserAAAAAAAAAAAAAAAAAAAAAAAAAA", Pass: "gwpassBBBBBBBBBBBBBBBBBBBBBBBBBB"}

func newTUNBroker() *tunBroker {
	return &tunBroker{phase: privileged.PhaseOff, wake: make(chan struct{})}
}

func (b *tunBroker) Endpoint() string        { return "" }
func (b *tunBroker) Trusted() (bool, string) { return true, "" }
func (b *tunBroker) Dial() (app.BrokerConn, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := &tunBrokerConn{b: b}
	b.conns = append(b.conns, c)
	return c, nil
}

func (b *tunBroker) bump(p privileged.TUNPhase) {
	b.phase = p
	b.gen++
	close(b.wake)
	b.wake = make(chan struct{})
}

func (b *tunBroker) info() privileged.TUNInfo {
	info := privileged.TUNInfo{Gen: b.gen, Phase: b.phase}
	if b.phase != privileged.PhaseOff {
		info.Gateway = cmdGateway
	}
	if b.phase == privileged.PhaseActive {
		info.Interface = "utun7"
	}
	return info
}

func (b *tunBroker) restart() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		c.dead = true
	}
	b.owner = nil
	b.bump(privileged.PhaseRecovering)
}

func (b *tunBroker) set(p privileged.TUNPhase) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bump(p)
}

func (b *tunBroker) seen() ([]string, []privileged.TUNSpec, privileged.TUNPhase) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.starts...), append([]privileged.TUNSpec(nil), b.specs...), b.phase
}

type tunBrokerConn struct {
	b       *tunBroker
	session string
	dead    bool
}

func (c *tunBrokerConn) gone() error {
	if c.dead {
		return io.EOF
	}
	return nil
}

func (c *tunBrokerConn) SetSession(id string) { c.b.mu.Lock(); c.session = id; c.b.mu.Unlock() }

func (c *tunBrokerConn) AcquireScope(string, privileged.ScopeSpec) error {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if err := c.gone(); err != nil {
		return err
	}
	c.b.owner = c
	return nil
}

func (c *tunBrokerConn) ReleaseScope(string) error {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if err := c.gone(); err != nil {
		return err
	}
	if c.b.owner == c {
		c.b.owner = nil
		if c.b.phase == privileged.PhaseActive {
			c.b.bump(privileged.PhaseOff)
		}
	}
	return nil
}

func (c *tunBrokerConn) StartTUN(_ string, spec privileged.TUNSpec) (privileged.TUNInfo, error) {
	b := c.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := c.gone(); err != nil {
		return privileged.TUNInfo{}, err
	}
	b.starts, b.specs = append(b.starts, c.session), append(b.specs, spec)
	if b.phase == privileged.PhaseOff {
		b.session = c.session
	}
	b.bump(privileged.PhaseActive)
	return b.info(), nil
}

func (c *tunBrokerConn) StopTUN(string) error {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if err := c.gone(); err != nil {
		return err
	}
	if c.b.phase != privileged.PhaseOff {
		c.b.bump(privileged.PhaseOff)
	}
	return nil
}

func (c *tunBrokerConn) TUNGateway() (privileged.TUNInfo, error) {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if err := c.gone(); err != nil {
		return privileged.TUNInfo{}, err
	}
	if c.b.phase == privileged.PhaseOff {
		return privileged.TUNInfo{}, &privileged.Error{Code: privileged.CodeNoTUN}
	}
	return c.b.info(), nil
}

func (c *tunBrokerConn) WatchTUN(since uint64, wait time.Duration) (privileged.TUNInfo, error) {
	deadline := time.Now().Add(wait)
	for {
		c.b.mu.Lock()
		if err := c.gone(); err != nil {
			c.b.mu.Unlock()
			return privileged.TUNInfo{}, err
		}
		info, wake := c.b.info(), c.b.wake
		c.b.mu.Unlock()
		left := time.Until(deadline)
		if info.Gen > since || left <= 0 {
			return info, nil
		}
		t := time.NewTimer(left)
		select {
		case <-wake:
		case <-t.C:
		}
		t.Stop()
	}
}

func (c *tunBrokerConn) Recover() (privileged.RecoveryReport, error) {
	return privileged.RecoveryReport{}, nil
}

func (c *tunBrokerConn) Close() error {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if !c.dead && c.b.owner == c {
		c.b.owner = nil
		if c.b.phase == privileged.PhaseActive {
			c.b.bump(privileged.PhaseOff)
		}
	}
	c.dead = true
	close(c.b.wake)
	c.b.wake = make(chan struct{})
	return nil
}

// withTUNBroker makes every command's app talk to b.
func withTUNBroker(t *testing.T, b *tunBroker) {
	t.Helper()
	old := testBroker
	testBroker = b
	t.Cleanup(func() { testBroker = old })
}

// waitFor waits for cond, failing with what after limit.
func waitFor(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// I2: `noctis up --system 3`, with no interface at all, takes its session back
// to a broker that restarted — the same session id, the same spec — and says
// once, on stderr, when the capture ends under it.
func TestUpModeThreeFollowsTheBroker(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	exec(t, "use", "Frankfurt")
	b := newTUNBroker()
	withTUNBroker(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	old := signalContext
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, func() {} }
	t.Cleanup(func() { signalContext = old })
	out, errw := &syncWriter{}, &syncWriter{}
	done := make(chan int, 1)
	go func() { done <- run([]string{"up", "--system", "3"}, out, errw) }()
	waitFor(t, 8*time.Second, "the session came up", func() bool { return strings.Contains(out.String(), "whole machine is captured") })

	b.restart()
	// The watch notices on its next answer, waits out its back-off, and the
	// reconnect follows at once.
	waitFor(t, 15*time.Second, "the session was taken back", func() bool {
		starts, _, phase := b.seen()
		return len(starts) == 2 && phase == privileged.PhaseActive
	})
	starts, specs, _ := b.seen()
	if starts[0] == "" || starts[1] != starts[0] || specs[1] != specs[0] {
		t.Fatalf("resumed as %q %+v, raised as %q %+v", starts[1], specs[1], starts[0], specs[0])
	}

	b.set(privileged.PhaseOff) // the broker restored for its own reasons
	waitFor(t, 5*time.Second, "the end was said", func() bool { return strings.Contains(errw.String(), "The capture ended") })
	cancel()
	if code := waitExit(t, done); code != exitCancelled {
		t.Fatalf("exit %d, stderr %q", code, errw.String())
	}
	if n := strings.Count(errw.String(), "The capture ended"); n != 1 {
		t.Errorf("the end was said %d times:\n%s", n, errw.String())
	}
}

// A capture that blocks under `noctis up` is said once, on stderr, with what
// to do; a block that clears is said too. Measured on 2026-11-18: with nothing
// said, the network just stopped on the command line while the TUI showed it.
func TestUpSaysTheCaptureBlockedAndResumed(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	exec(t, "use", "Frankfurt")
	b := newTUNBroker()
	withTUNBroker(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	old := signalContext
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, func() {} }
	t.Cleanup(func() { signalContext = old })
	out, errw := &syncWriter{}, &syncWriter{}
	done := make(chan int, 1)
	go func() { done <- run([]string{"up", "--system", "3"}, out, errw) }()
	waitFor(t, 8*time.Second, "the session came up", func() bool { return strings.Contains(out.String(), "whole machine is captured") })

	b.set(privileged.PhaseBlocked)
	waitFor(t, 5*time.Second, "the block was said", func() bool { return strings.Contains(errw.String(), "Traffic is blocked") })
	b.set(privileged.PhaseBlocked) // a second answer in the same phase is not news
	b.set(privileged.PhaseActive)
	waitFor(t, 5*time.Second, "the resume was said", func() bool { return strings.Contains(errw.String(), "tunnelled again") })
	cancel()
	waitExit(t, done)
	if n := strings.Count(errw.String(), "Traffic is blocked"); n != 1 {
		t.Errorf("the block was said %d times:\n%s", n, errw.String())
	}
	if !strings.Contains(errw.String(), "Ctrl+C") {
		t.Errorf("the block line does not say what to do: %q", errw.String())
	}
}

// Under --json a block and a resume are events.
func TestUpJSONSaysTheCaptureBlockedAndResumed(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	exec(t, "use", "Frankfurt")
	b := newTUNBroker()
	withTUNBroker(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	old := signalContext
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, func() {} }
	t.Cleanup(func() { signalContext = old })
	out, errw := &syncWriter{}, &syncWriter{}
	done := make(chan int, 1)
	go func() { done <- run([]string{"up", "--json", "--system", "3"}, out, errw) }()
	waitFor(t, 8*time.Second, "the session came up", func() bool { return strings.Contains(out.String(), `"event":"ready"`) })
	b.set(privileged.PhaseBlocked)
	waitFor(t, 5*time.Second, "the block was emitted", func() bool { return strings.Contains(out.String(), `"event":"captureBlocked"`) })
	b.set(privileged.PhaseActive)
	waitFor(t, 5*time.Second, "the resume was emitted", func() bool { return strings.Contains(out.String(), `"event":"captureResumed"`) })
	cancel()
	waitExit(t, done)
	if strings.Contains(errw.String(), "Traffic is blocked") {
		t.Errorf("--json said the block in text too: %q", errw.String())
	}
}

// Under --json the capture's end is an event on stdout, like every other.
func TestUpJSONSaysACaptureEnded(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	exec(t, "use", "Frankfurt")
	b := newTUNBroker()
	withTUNBroker(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	old := signalContext
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, func() {} }
	t.Cleanup(func() { signalContext = old })
	out, errw := &syncWriter{}, &syncWriter{}
	done := make(chan int, 1)
	go func() { done <- run([]string{"up", "--json", "--system", "3"}, out, errw) }()
	waitFor(t, 8*time.Second, "the session came up", func() bool { return strings.Contains(out.String(), `"event":"ready"`) })
	b.set(privileged.PhaseOff)
	waitFor(t, 5*time.Second, "the end was emitted", func() bool { return strings.Contains(out.String(), `"event":"captureEnded"`) })
	cancel()
	waitExit(t, done)
	if strings.Contains(errw.String(), "The capture ended") {
		t.Errorf("--json said the end in text too: %q", errw.String())
	}
}

// I2: a session the plain manager holds is taken back to a restarted broker
// while the manager waits at its prompt, by the session's watcher: the manager
// itself only reads what the watcher heard.
func TestPlainModeThreeFollowsTheBroker(t *testing.T) {
	sandbox(t)
	installFakeCores(t, "sing-box")
	exec(t, "add", trojanLink)
	exec(t, "use", "Frankfurt")
	b := newTUNBroker()
	a, err := app.Open(app.Options{Env: osEnv(), Cat: i18n.Default})
	if err != nil {
		t.Fatal(err)
	}
	a.Broker = b
	r, err := a.Up(context.Background(), app.UpInput{SystemMode: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Stop(context.Background())
	inR, inW := io.Pipe()
	out := &syncWriter{}
	p := &plainUI{e: &env{out: out, cat: i18n.Default}, a: a, in: bufio.NewReader(inR), out: out}
	ended := make(chan bool, 1)
	go func() { ended <- p.waitSession(a) }()
	waitFor(t, 5*time.Second, "the prompt", func() bool { return strings.Contains(out.String(), "check the capture") })

	b.restart()
	waitFor(t, 15*time.Second, "the session was taken back", func() bool {
		starts, _, phase := b.seen()
		return len(starts) == 2 && phase == privileged.PhaseActive
	})
	if starts, _, _ := b.seen(); starts[1] != r.ID {
		t.Fatalf("resumed for %q, the session is %q", starts[1], r.ID)
	}
	// The manager reads the watcher: active again, so nothing to answer.
	waitFor(t, 5*time.Second, "the watcher heard it", func() bool {
		w, ok := a.TUNWatched()
		return ok && w.Info.Phase == privileged.PhaseActive
	})
	_, _ = io.WriteString(inW, "c\n")
	_, _ = io.WriteString(inW, "\n")
	select {
	case restored := <-ended:
		if restored {
			t.Error("a resumed session was restored")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the manager did not leave the session")
	}
	if strings.Contains(out.String(), "Traffic is blocked") || strings.Contains(out.String(), "The capture ended") {
		t.Errorf("the manager saw a fault:\n%s", out.String())
	}
}

// F8, plain: why the session's last reconnect failed is on the manager's
// status line, through the sanitiser.
func TestPlainShowsAFailedReconnect(t *testing.T) {
	tun := &fakeTUN{watches: []app.TUNWatch{{
		Info: privileged.TUNInfo{Phase: privileged.PhaseRecovering},
		Err:  errors.New("dial \x1b[31munix\x1b[0m: no such file"),
	}}}
	p, out := plainWith()
	if p.tunCheck(tun) {
		t.Fatal("a check restored")
	}
	got := out.String()
	if !strings.Contains(got, "Reconnecting to the privileged component…") ||
		!strings.Contains(got, "The last attempt to reconnect failed: dial unix: no such file") || strings.Contains(got, "\x1b") {
		t.Errorf("the check said:\n%q", got)
	}
}

// F6, plain: a failed DNS write is on the manager's status line, through the
// sanitiser, while the capture reads active.
func TestPlainShowsADNSWarning(t *testing.T) {
	tun := &fakeTUN{watches: []app.TUNWatch{{
		Info: privileged.TUNInfo{Phase: privileged.PhaseActive, Warning: "no DNS \x1b[31mfor you"},
	}}}
	p, out := plainWith()
	if p.tunCheck(tun) {
		t.Fatal("a check restored")
	}
	got := out.String()
	if !strings.Contains(got, "Warning: no DNS for you") || strings.Contains(got, "\x1b") {
		t.Errorf("the check said:\n%q", got)
	}
}

// F6, status: an active capture whose DNS write failed says so beside "captured".
func TestStatusShowsADNSWarning(t *testing.T) {
	sandbox(t)
	dirOut, _, _ := exec(t, "paths", "--json")
	reg := observe.Open(rootPath(t, dirOut, "run"))
	if err := reg.Write(&observe.Record{SessionID: "eeee0000-0000-4000-8000-000000000000", Surface: "system", Mode: 3, Server: "Frankfurt",
		Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active, StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	old := statusTUNState
	t.Cleanup(func() { statusTUNState = old })
	statusTUNState = func(*app.App) (privileged.TUNInfo, error) {
		return privileged.TUNInfo{Phase: privileged.PhaseActive, Warning: "the DNS \x1b[31mwrite failed"}, nil
	}
	out, _, code := exec(t, "status")
	if code != exitOK || !strings.Contains(out, "captured, but the DNS write failed") || strings.Contains(out, "\x1b") {
		t.Errorf("exit %d, out %q", code, out)
	}
}

// M1: `noctis status` shows a mode-3 record's capture as the broker has it,
// and "captured?" when the broker cannot say, or not in time.
func TestStatusShowsTheCapturePhase(t *testing.T) {
	sandbox(t)
	dirOut, _, _ := exec(t, "paths", "--json")
	reg := observe.Open(rootPath(t, dirOut, "run"))
	if err := reg.Write(&observe.Record{SessionID: "eeee0000-0000-4000-8000-000000000000", Surface: "system", Mode: 3, Server: "Frankfurt",
		Owner: observe.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix()}, Lifecycle: observe.Active, StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	old, oldWait := statusTUNState, statusTUNWait
	t.Cleanup(func() { statusTUNState, statusTUNWait = old, oldWait })
	for phase, want := range map[privileged.TUNPhase]string{
		privileged.PhaseActive:     "captured  ",
		privileged.PhaseBlocked:    "blocked",
		privileged.PhaseRecovering: "reconnecting",
		privileged.PhaseOff:        "ended",
		privileged.PhasePreparing:  "captured?",
	} {
		statusTUNState = func(*app.App) (privileged.TUNInfo, error) { return privileged.TUNInfo{Phase: phase}, nil }
		if out, _, code := exec(t, "status"); code != exitOK || !strings.Contains(out, want) {
			t.Errorf("%s: exit %d, out %q", phase, code, out)
		}
	}
	statusTUNState = func(*app.App) (privileged.TUNInfo, error) { return privileged.TUNInfo{}, errors.New("no socket") }
	if out, _, _ := exec(t, "status"); !strings.Contains(out, "captured?") {
		t.Errorf("an unreachable broker: %q", out)
	}
	statusTUNWait = 20 * time.Millisecond
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	statusTUNState = func(*app.App) (privileged.TUNInfo, error) {
		<-release
		return privileged.TUNInfo{Phase: privileged.PhaseActive}, nil
	}
	start := time.Now()
	if out, _, _ := exec(t, "status"); !strings.Contains(out, "captured?") || time.Since(start) > 2*time.Second {
		t.Errorf("a broker that does not answer: %q after %v", out, time.Since(start))
	}
	// The real read, on this machine, has no broker to ask.
	statusTUNState, statusTUNWait = old, oldWait
	if out, _, _ := exec(t, "status"); !strings.Contains(out, "captured?") {
		t.Errorf("no broker here: %q", out)
	}
}

// A capture that ends under `run`'s command is said once on stderr.
func TestRunSaysACaptureEnded(t *testing.T) {
	var out, errw strings.Builder
	e := &env{out: &out, errw: &errw, cat: i18n.Default}
	e.runEvent(app.TUNEnded{}, nil)
	if !strings.Contains(errw.String(), "noctis: The capture ended") {
		t.Errorf("stderr %q", errw.String())
	}
}
