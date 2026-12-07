package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/compile"
	"noctis/internal/observe"
	"noctis/internal/privileged"
	"noctis/internal/runtimefs"
)

// The production seams, as they were before TestMain replaced them.
var (
	defaultDialTUN      func() (tunConn, error)
	defaultOpenRegistry func() (*observe.Registry, error)
)

// The real dial reaches this machine's broker or reports why not, and never
// hands back a typed nil that would read as a connection.
func TestDialTUNSeam(t *testing.T) {
	if c, err := defaultDialTUN(); err == nil {
		_ = c.Close() // a broker is installed here; a dial and a close touch nothing
	} else if c != nil {
		t.Errorf("a failed dial returned %#v", c)
	}
	if c, err := asTUNConn(nil, errors.New("no broker")); c != nil || err == nil {
		t.Errorf("asTUNConn(nil, err) = %#v, %v", c, err)
	}
	if c, err := asTUNConn(&privileged.Conn{}, nil); c == nil || err != nil {
		t.Errorf("asTUNConn(conn, nil) = %#v, %v", c, err)
	}
}

// The registry the helper writes is the one the CLI reads: the runtime root
// the environment names.
func TestRegistrySeam(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("LOCALAPPDATA", home)
	// The CLI has not run here: nothing reads a registry, and the helper
	// makes none of the CLI's directories.
	if reg, err := defaultOpenRegistry(); !errors.Is(err, errNoCLI) {
		t.Fatalf("before the CLI ran: registry = %v, %v", reg, err)
	}
	if left, _ := os.ReadDir(home); len(left) != 0 {
		t.Fatalf("the helper made %v in a home the CLI never ran in", left)
	}
	// The CLI's first run makes its roots; from then on the helper publishes.
	if _, err := runtimefs.Open(runtimefs.OSEnv()); err != nil {
		t.Fatal(err)
	}
	reg, err := defaultOpenRegistry()
	if err != nil || !strings.HasPrefix(reg.Dir(), home) {
		t.Fatalf("registry = %v, %v", reg, err)
	}
	env := runtimefs.Env{GOOS: "darwin", Getenv: func(string) string { return "" }}
	if _, err := registryIn(env); err == nil {
		t.Error("a registry with no home")
	}
}

// tunReply is one broker answer a fake connection hands back.
type tunReply struct {
	info privileged.TUNInfo
	err  error
}

// fakeTUNConn is a broker connection the test scripts: TUNGateway answers
// gateway, and each WatchTUN takes the next reply off watches, waiting for
// one until the connection is closed.
type fakeTUNConn struct {
	gateway tunReply
	watches chan tunReply
	closed  chan struct{}
	once    sync.Once

	mu     sync.Mutex
	sinces []uint64
}

func newFakeTUNConn(gateway tunReply) *fakeTUNConn {
	return &fakeTUNConn{gateway: gateway, watches: make(chan tunReply, 16), closed: make(chan struct{})}
}

func (c *fakeTUNConn) TUNGateway() (privileged.TUNInfo, error) { return c.gateway.info, c.gateway.err }

func (c *fakeTUNConn) WatchTUN(since uint64, _ time.Duration) (privileged.TUNInfo, error) {
	c.mu.Lock()
	c.sinces = append(c.sinces, since)
	c.mu.Unlock()
	select {
	case r := <-c.watches:
		return r.info, r.err
	case <-c.closed:
		return privileged.TUNInfo{}, errors.New("use of closed connection")
	}
}

func (c *fakeTUNConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *fakeTUNConn) watchedSince() []uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]uint64(nil), c.sinces...)
}

// useBroker makes dialTUN hand out the given connections in order, a nil one
// standing for a dial that fails, and fail once they are used up.
func useBroker(t *testing.T, conns ...*fakeTUNConn) {
	t.Helper()
	prev := dialTUN
	var mu sync.Mutex
	dialTUN = func() (tunConn, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(conns) == 0 {
			return nil, errors.New("no broker")
		}
		c := conns[0]
		conns = conns[1:]
		if c == nil {
			return nil, errors.New("no broker")
		}
		return c, nil
	}
	t.Cleanup(func() { dialTUN = prev })
}

// fastTUN shortens the watch's pauses for a test.
func fastTUN(t *testing.T) {
	t.Helper()
	prevRetry, prevFirst := tunRetry, tunFirstWait
	tunRetry, tunFirstWait = 10*time.Millisecond, 2*time.Second
	t.Cleanup(func() { tunRetry, tunFirstWait = prevRetry, prevFirst })
}

func activeAt(gen uint64, port int) privileged.TUNInfo {
	return privileged.TUNInfo{Interface: "utun7", Gen: gen, Phase: privileged.PhaseActive,
		Gateway: privileged.Upstream{Port: port, User: testGW.User, Pass: testGW.Pass}}
}

func coded(code string) error { return &privileged.Error{Code: code, Message: "test"} }

func TestTUNStateOf(t *testing.T) {
	gw := compile.Gateway{Port: 41000, User: testGW.User, Pass: testGW.Pass}
	for name, tc := range map[string]struct {
		info  privileged.TUNInfo
		err   error
		want  tunState
		known bool
	}{
		"active":           {info: activeAt(3, 41000), want: tunState{mode: tunThrough, gen: 3, gw: gw}, known: true},
		"active, no gw":    {info: privileged.TUNInfo{Gen: 3, Phase: privileged.PhaseActive}, want: tunState{mode: tunHeld, gen: 3}, known: true},
		"off":              {info: privileged.TUNInfo{Gen: 4, Phase: privileged.PhaseOff}, want: tunState{mode: tunDirect, gen: 4}, known: true},
		"no phase":         {info: privileged.TUNInfo{}, want: tunState{mode: tunDirect}, known: true},
		"blocked":          {info: privileged.TUNInfo{Gen: 5, Phase: privileged.PhaseBlocked}, want: tunState{mode: tunHeld, gen: 5}, known: true},
		"preparing":        {info: privileged.TUNInfo{Gen: 6, Phase: privileged.PhasePreparing}, want: tunState{mode: tunHeld, gen: 6}, known: true},
		"recovering":       {info: privileged.TUNInfo{Gen: 7, Phase: privileged.PhaseRecovering}, want: tunState{mode: tunHeld, gen: 7}, known: true},
		"no_tun":           {err: coded(privileged.CodeNoTUN), want: tunState{mode: tunDirect}, known: true},
		"unsupported":      {err: coded(privileged.CodeUnsupported), want: tunState{mode: tunDirect}, known: true},
		"restore_failed":   {err: coded(privileged.CodeRestoreFailed), want: tunState{mode: tunHeld}, known: true},
		"denied":           {err: coded(privileged.CodeDenied)},
		"connection error": {err: errors.New("broken pipe")},
	} {
		got, known := tunStateOf(tc.info, tc.err)
		if got != tc.want || known != tc.known {
			t.Errorf("%s: %+v %v, want %+v %v", name, got, known, tc.want, tc.known)
		}
	}
}

func TestTUNStateSameCore(t *testing.T) {
	a := tunState{mode: tunThrough, gen: 1, gw: compile.Gateway{Port: 1}}
	for _, tc := range []struct {
		b    tunState
		same bool
	}{
		{a, true},
		{tunState{mode: tunThrough, gen: 2, gw: a.gw}, false},
		{tunState{mode: tunThrough, gen: 1, gw: compile.Gateway{Port: 2}}, false},
		{tunState{mode: tunDirect, gen: 1}, false},
	} {
		if got := a.sameCore(tc.b); got != tc.same {
			t.Errorf("sameCore(%+v) = %v", tc.b, got)
		}
	}
	// Outside mode 3 the generation means nothing to the core.
	if !(tunState{mode: tunDirect, gen: 1}).sameCore(tunState{mode: tunDirect, gen: 9}) {
		t.Error("a direct core restarted for a generation")
	}
}

// collectStates runs a watch and gathers what it reports.
func collectStates(t *testing.T) (*tunFollower, chan tunState) {
	t.Helper()
	ch := make(chan tunState, 32)
	f := newTUNFollower(dialTUN)
	f.start(func(st tunState) { ch <- st })
	t.Cleanup(f.stop)
	return f, ch
}

func nextState(t *testing.T, ch chan tunState) tunState {
	t.Helper()
	select {
	case st := <-ch:
		return st
	case <-time.After(5 * time.Second):
		t.Fatal("the watch reported nothing")
		return tunState{}
	}
}

func noState(t *testing.T, ch chan tunState) {
	t.Helper()
	select {
	case st := <-ch:
		t.Fatalf("the watch reported %+v", st)
	case <-time.After(50 * time.Millisecond):
	}
}

// With no broker the helper is the helper of today, and the watch keeps
// looking for one without reporting anything new until it answers.
func TestFollowerWithoutABroker(t *testing.T) {
	fastTUN(t)
	conn := newFakeTUNConn(tunReply{info: activeAt(2, 41000)})
	useBroker(t, nil, nil, conn)
	f, ch := collectStates(t)
	if st := nextState(t, ch); st.mode != tunDirect {
		t.Fatalf("no broker: %+v", st)
	}
	if st := f.first(time.Second); st.mode != tunDirect {
		t.Errorf("first = %+v", st)
	}
	if st := nextState(t, ch); st.mode != tunThrough || st.gen != 2 || st.gw.Port != 41000 {
		t.Fatalf("the broker came: %+v", st)
	}
}

// The watch reads the capture at once, then waits for each generation after
// the last it saw; a no_tun refusal is no capture, a restore_failed one holds
// the core, and a connection that fails is redialled after a pause, with the
// last state standing meanwhile.
func TestFollowerFollowsTheCapture(t *testing.T) {
	fastTUN(t)
	first := newFakeTUNConn(tunReply{err: coded(privileged.CodeNoTUN)})
	second := newFakeTUNConn(tunReply{info: activeAt(9, 41009)})
	useBroker(t, first, nil, second)
	_, ch := collectStates(t)
	if st := nextState(t, ch); st.mode != tunDirect {
		t.Fatalf("no capture: %+v", st)
	}
	first.watches <- tunReply{info: activeAt(4, 41004)}
	if st := nextState(t, ch); st.mode != tunThrough || st.gen != 4 {
		t.Fatalf("active: %+v", st)
	}
	first.watches <- tunReply{info: activeAt(4, 41004)} // the wait ran out; nothing changed
	noState(t, ch)
	first.watches <- tunReply{err: coded(privileged.CodeRestoreFailed)}
	if st := nextState(t, ch); st.mode != tunHeld {
		t.Fatalf("restore failed: %+v", st)
	}
	first.watches <- tunReply{info: privileged.TUNInfo{Gen: 6, Phase: privileged.PhaseBlocked}}
	noState(t, ch) // still held
	first.watches <- tunReply{err: errors.New("broken pipe")}
	if st := nextState(t, ch); st.mode != tunThrough || st.gen != 9 {
		t.Fatalf("after a redial: %+v", st)
	}
	if got := first.watchedSince(); len(got) != 5 || got[0] != 0 || got[1] != 4 || got[2] != 4 || got[3] != 4 || got[4] != 6 {
		t.Errorf("first connection watched since %v", got)
	}
	select {
	case <-first.closed:
	default:
		t.Error("the failed connection was left open")
	}
}

// A first read the broker refuses without a code is a failed connection too:
// redialled, with no capture assumed meanwhile.
func TestFollowerFirstReadFails(t *testing.T) {
	fastTUN(t)
	bad := newFakeTUNConn(tunReply{err: coded(privileged.CodeDenied)})
	good := newFakeTUNConn(tunReply{info: activeAt(1, 41001)})
	useBroker(t, bad, good)
	_, ch := collectStates(t)
	if st := nextState(t, ch); st.mode != tunThrough {
		t.Fatalf("after a refused first read: %+v", st)
	}
	select {
	case <-bad.closed:
	default:
		t.Error("the refused connection was left open")
	}
}

// A stopped watch closes its connection, which ends a watch blocked in its
// wait, and a dial that lands after the stop is closed at once.
func TestFollowerStop(t *testing.T) {
	fastTUN(t)
	conn := newFakeTUNConn(tunReply{info: activeAt(1, 41001)})
	useBroker(t, conn)
	f, ch := collectStates(t)
	nextState(t, ch)
	f.stop()
	f.stop() // twice is fine
	select {
	case <-conn.closed:
	case <-time.After(time.Second):
		t.Fatal("the connection outlived the watch")
	}

	late := newFakeTUNConn(tunReply{})
	g := newTUNFollower(func() (tunConn, error) { return late, nil })
	g.stop()
	if _, err := g.connect(); err == nil {
		t.Error("a stopped watch connected")
	}
	select {
	case <-late.closed:
	default:
		t.Error("a dial after the stop was left open")
	}
	// A stopped watch that is still pausing ends.
	h := newTUNFollower(func() (tunConn, error) { return nil, errors.New("no broker") })
	h.start(func(tunState) {})
	h.stop()
	// A watch whose first answer is slow reads as no capture.
	slow := newTUNFollower(func() (tunConn, error) { return nil, errors.New("no broker") })
	if st := slow.first(time.Millisecond); st.mode != tunDirect {
		t.Errorf("a slow first answer: %+v", st)
	}
}

// A stop that lands while the watch pauses after a coded refusal ends it.
func TestFollowerStopDuringARefusalPause(t *testing.T) {
	prev := tunRetry
	tunRetry = time.Hour
	t.Cleanup(func() { tunRetry = prev })
	conn := newFakeTUNConn(tunReply{info: activeAt(1, 41001)})
	useBroker(t, conn)
	f, ch := collectStates(t)
	nextState(t, ch)
	conn.watches <- tunReply{err: coded(privileged.CodeNoTUN)}
	nextState(t, ch)
	f.stop()
}

// runningConfig reads the config the running core was started with, or ""
// while a restart has none on disk.
func runningConfig(t *testing.T, s *supervisor) string {
	t.Helper()
	s.mu.Lock()
	path := s.cfgPath
	s.mu.Unlock()
	data, _ := os.ReadFile(path)
	return string(data)
}

func childPID(s *supervisor) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// waitUntil polls cond for up to five seconds.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// noChildExit fails if the extension has been told the core exited.
func noChildExit(t *testing.T, events chan testEvent) {
	t.Helper()
	for {
		select {
		case ev := <-events:
			if ev.name == "child_exit" {
				t.Fatalf("the extension heard of an exit: %#v", ev.payload)
			}
		default:
			return
		}
	}
}

// browserRecords lists the live browser records in the test registry.
func browserRecords(t *testing.T) []observe.Record {
	t.Helper()
	reg, err := openRegistry()
	if err != nil {
		t.Fatal(err)
	}
	l, err := reg.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []observe.Record
	for _, e := range l.Entries {
		if e.Record.Surface == observe.SurfaceBrowser && e.Record.Owner.PID == os.Getpid() {
			out = append(out, e.Record)
		}
	}
	return out
}

// The helper follows the capture: its core starts through the gateway while
// mode 3 is active, restarts on the same port when the generation moves,
// comes back as it always ran when the capture goes, stays stopped while the
// machine is held fail-closed, and returns through the gateway after -- and
// the extension hears of none of it, because the browser's proxy stays put.
func TestHelperRestartsOnGenChange(t *testing.T) {
	fastTUN(t)
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	conn := newFakeTUNConn(tunReply{info: activeAt(1, 41001)})
	useBroker(t, conn)
	notify, events := collectNotify()
	sup := newSupervisor(notify)
	sup.setBindPref("en9")

	port, err := sup.start(singBoxCore{}, socksConfig(nil))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	cfg := runningConfig(t, sup)
	if !strings.Contains(cfg, `"server_port": 41001`) || strings.Contains(cfg, "bind_interface") {
		t.Fatalf("the first core does not dial the gateway:\n%s", cfg)
	}
	if got := sup.boundInterface(); got != "" {
		t.Errorf("the helper binds %q under mode 3", got)
	}
	if gw, ok := sup.tunGateway(); !ok || gw.Port != 41001 {
		t.Errorf("tunGateway = %+v %v", gw, ok)
	}
	recs := browserRecords(t)
	if len(recs) != 1 || !recs[0].TUNAware || recs[0].Child.PID != childPID(sup) || recs[0].Core.ID != "sing-box" {
		t.Fatalf("records = %+v", recs)
	}
	id := recs[0].SessionID

	// A new generation: a new gateway, the same port, a new child.
	pid := childPID(sup)
	conn.watches <- tunReply{info: activeAt(2, 41002)}
	waitUntil(t, "the restart through the new gateway", func() bool {
		return childPID(sup) != pid && childPID(sup) != 0 && strings.Contains(runningConfig(t, sup), `"server_port": 41002`)
	})
	if got := sup.currentPort(); got != port {
		t.Errorf("the port moved from %d to %d", port, got)
	}
	waitUntil(t, "the record to follow the child", func() bool {
		r := browserRecords(t)
		return len(r) == 1 && r[0].Child.PID == childPID(sup)
	})
	if r := browserRecords(t); r[0].SessionID != id || r[0].Generation != 2 {
		t.Errorf("the restart is a new session: %+v", r[0])
	}

	// The capture goes: the core runs as it always has, bound again.
	pid = childPID(sup)
	conn.watches <- tunReply{info: privileged.TUNInfo{Gen: 3, Phase: privileged.PhaseOff}}
	waitUntil(t, "the restart without the gateway", func() bool {
		return childPID(sup) != pid && childPID(sup) != 0 && strings.Contains(runningConfig(t, sup), `"bind_interface": "en9"`)
	})
	if strings.Contains(runningConfig(t, sup), "41002") {
		t.Error("the gateway outlived the capture")
	}

	// Active again, then held: the core stops, and nothing replaces it.
	conn.watches <- tunReply{info: activeAt(4, 41004)}
	waitUntil(t, "the restart through the gateway", func() bool {
		return childPID(sup) != 0 && strings.Contains(runningConfig(t, sup), `"server_port": 41004`)
	})
	conn.watches <- tunReply{info: privileged.TUNInfo{Gen: 5, Phase: privileged.PhaseBlocked}}
	waitUntil(t, "the core to stop", func() bool { return sup.currentPort() == 0 })
	time.Sleep(50 * time.Millisecond)
	if sup.currentPort() != 0 {
		t.Fatal("a core runs on a machine held fail-closed")
	}
	if r := browserRecords(t); len(r) != 0 {
		t.Errorf("a record stands for a stopped core: %+v", r)
	}
	if got := sup.boundInterface(); got != "" {
		t.Errorf("the helper binds %q while held", got)
	}

	// The capture recovers: back through the gateway, on the same port.
	conn.watches <- tunReply{info: activeAt(6, 41006)}
	waitUntil(t, "the core to come back", func() bool {
		return sup.currentPort() == port && strings.Contains(runningConfig(t, sup), `"server_port": 41006`)
	})
	noChildExit(t, events)

	sup.stop()
	waitEvent(t, events, "child_exit", 5*time.Second)
	if r := browserRecords(t); len(r) != 0 {
		t.Errorf("a record outlived the stop: %+v", r)
	}
	select {
	case <-conn.closed:
	case <-time.After(time.Second):
		t.Error("the watch outlived the session")
	}
}

// pingData asks the helper for a ping, the way the extension's health tick
// does.
func pingData(t *testing.T, sup *supervisor) map[string]any {
	t.Helper()
	a := dispatch(msgFor(t, `{"id":"p","type":"ping"}`), sup, log.New(io.Discard, "", 0))
	data, ok := a.Data.(map[string]any)
	if !a.OK || !ok {
		t.Fatalf("ping = %+v", a)
	}
	return data
}

// While mode 3 holds the core stopped, a ping still names the session's port
// and says the core is held. A port of 0 read as a dead core to the
// extension, whose reload then ended the very session that was about to come
// back. Held to active then brings the core back on that same port, with no
// reload at all.
func TestPingReportsAHeldSessionsPort(t *testing.T) {
	fastTUN(t)
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	conn := newFakeTUNConn(tunReply{info: activeAt(1, 41001)})
	useBroker(t, conn)
	notify, events := collectNotify()
	sup := newSupervisor(notify)
	port, err := sup.start(singBoxCore{}, socksConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	if d := pingData(t, sup); d["corePort"] != port || d["held"] != nil || d["restarting"] != nil {
		t.Fatalf("a running session's ping = %v", d)
	}

	conn.watches <- tunReply{info: privileged.TUNInfo{Gen: 2, Phase: privileged.PhaseBlocked}}
	waitUntil(t, "the hold", func() bool { return sup.currentPort() == 0 && pingData(t, sup)["held"] == true })
	if d := pingData(t, sup); d["corePort"] != port {
		t.Fatalf("a held session's ping = %v, want port %d", d, port)
	}

	conn.watches <- tunReply{info: activeAt(3, 41003)}
	waitUntil(t, "the core to come back", func() bool { return sup.currentPort() == port })
	if d := pingData(t, sup); d["corePort"] != port || d["held"] != nil {
		t.Errorf("the recovered session's ping = %v", d)
	}
	if !strings.Contains(runningConfig(t, sup), `"server_port": 41003`) {
		t.Error("the recovered core is not through the new gateway")
	}
	noChildExit(t, events)
	sup.stop()
	waitEvent(t, events, "child_exit", 5*time.Second)
	if d := pingData(t, sup); d["corePort"] != 0 {
		t.Errorf("a ping after the stop = %v", d)
	}
}

// A ping while the watch restarts the core says so, with the session's port.
func TestSessionPortWhileRestarting(t *testing.T) {
	sup := newSupervisor(nil)
	sup.mu.Lock()
	sup.want = sup.newSession(singBoxCore{}, "", nil, 4242)
	sup.retuning = true
	sup.mu.Unlock()
	if d := pingData(t, sup); d["corePort"] != 4242 || d["restarting"] != true || d["held"] != nil {
		t.Errorf("ping mid-restart = %v", d)
	}
}

// A launch that finishes after its session ended writes no record back: the
// record endSession withdrew stays withdrawn.
func TestPublishAfterTheSessionEnded(t *testing.T) {
	sup := newSupervisor(nil)
	sess := sup.newSession(singBoxCore{}, "", nil, 1)
	sup.mu.Lock()
	sup.want, sup.follow = sess, newTUNFollower(dialTUN)
	sup.mu.Unlock()
	sup.publish(sess, os.Getpid(), time.Now())
	if r := browserRecords(t); len(r) != 1 {
		t.Fatalf("records = %+v", r)
	}
	sup.endSession(sess)
	sup.publish(sess, os.Getpid(), time.Now())
	if r := browserRecords(t); len(r) != 0 {
		t.Errorf("a withdrawn record came back: %+v", r)
	}
}

// A retune whose session a stop ended mid-restart leaves the stop's reset
// state alone: no stale capture state outlives the session.
func TestRetuneAfterAStopKeepsTheReset(t *testing.T) {
	fastTUN(t)
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	prevGrace := stopGrace
	stopGrace = 400 * time.Millisecond
	t.Cleanup(func() { stopGrace = prevGrace })
	sup := newSupervisor(nil)
	// No broker: the session runs as today, with a core that ignores SIGTERM,
	// so the restart below waits out the grace period inside quietStop.
	if _, err := sup.start(singBoxCore{}, socksConfig(map[string]any{"test_behavior": "ignoreterm"})); err != nil {
		t.Fatal(err)
	}
	sup.mu.Lock()
	f := sup.follow
	sup.mu.Unlock()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		time.Sleep(100 * time.Millisecond) // the restart is waiting on the old core
		sup.stop()
	}()
	sup.retune(f, tunState{mode: tunHeld, gen: 7})
	<-stopped // stop reads stopGrace, which the cleanup restores
	sup.mu.Lock()
	defer sup.mu.Unlock()
	if sup.applied.mode != tunDirect || sup.want != nil {
		t.Errorf("after the stop: applied %+v, want %v", sup.applied, sup.want)
	}
}

// A start while the machine is held fail-closed is refused, and starts
// nothing: the browser has nowhere to go.
func TestHelperStartWhileHeld(t *testing.T) {
	fastTUN(t)
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	conn := newFakeTUNConn(tunReply{info: privileged.TUNInfo{Gen: 2, Phase: privileged.PhaseBlocked}})
	useBroker(t, conn)
	sup := newSupervisor(nil)
	if _, err := sup.start(singBoxCore{}, socksConfig(nil)); !errors.Is(err, errTUNHeld) {
		t.Fatalf("start while held: %v", err)
	}
	if sup.currentPort() != 0 || len(browserRecords(t)) != 0 {
		t.Error("something started")
	}
	select {
	case <-conn.closed:
	case <-time.After(time.Second):
		t.Error("the watch outlived the refused start")
	}
}

// A start replaces a session held stopped: the extension starting again is a
// new session, with a watch of its own.
func TestHelperStartReplacesAHeldSession(t *testing.T) {
	fastTUN(t)
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	held := newFakeTUNConn(tunReply{info: activeAt(1, 41001)})
	fresh := newFakeTUNConn(tunReply{info: activeAt(3, 41003)})
	useBroker(t, held, fresh)
	sup := newSupervisor(nil)
	if _, err := sup.start(singBoxCore{}, socksConfig(nil)); err != nil {
		t.Fatal(err)
	}
	held.watches <- tunReply{info: privileged.TUNInfo{Gen: 2, Phase: privileged.PhaseBlocked}}
	waitUntil(t, "the hold", func() bool { return sup.currentPort() == 0 })
	if _, err := sup.start(singBoxCore{}, socksConfig(nil)); err != nil {
		t.Fatalf("a start after the hold: %v", err)
	}
	if !strings.Contains(runningConfig(t, sup), `"server_port": 41003`) {
		t.Error("the new session is not built for the capture it found")
	}
	select {
	case <-held.closed:
	case <-time.After(time.Second):
		t.Error("the held session's watch outlived it")
	}
	sup.stop()
}

// A core the watch cannot bring back is reported as an exit, once, so the
// extension stops pointing the browser at a port with nothing behind it; the
// session is over and a later change of the capture starts nothing.
func TestHelperRestartThatFails(t *testing.T) {
	fastTUN(t)
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	prevBind := coreBindTimeout
	// Short enough for the core that never binds, long enough for the first
	// one to bind under the race detector on a loaded machine.
	coreBindTimeout = 2 * time.Second
	t.Cleanup(func() { coreBindTimeout = prevBind })
	conn := newFakeTUNConn(tunReply{info: activeAt(1, 41001)})
	useBroker(t, conn)
	notify, events := collectNotify()
	sup := newSupervisor(notify)
	if _, err := sup.start(singBoxCore{}, socksConfig(nil)); err != nil {
		t.Fatal(err)
	}
	// The next core never binds its port.
	sup.mu.Lock()
	sup.want.raw = socksConfig(map[string]any{"test_behavior": "nobind"})
	sup.mu.Unlock()
	conn.watches <- tunReply{info: activeAt(2, 41002)}
	ev := waitEvent(t, events, "child_exit", 10*time.Second)
	if m, ok := ev.payload.(map[string]any); !ok || !strings.Contains(m["error"].(string), "did not bind socks") {
		t.Errorf("child_exit = %#v", ev.payload)
	}
	waitUntil(t, "the session to end", func() bool {
		sup.mu.Lock()
		defer sup.mu.Unlock()
		return sup.want == nil
	})
	time.Sleep(100 * time.Millisecond)
	noChildExit(t, events) // said once
	if len(browserRecords(t)) != 0 {
		t.Error("a record stands for a session that is over")
	}
}

// A relaunched core that exits by itself during startup is told once too,
// however its exit races the readiness check.
func TestHelperRestartThatExits(t *testing.T) {
	fastTUN(t)
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	conn := newFakeTUNConn(tunReply{info: activeAt(1, 41001)})
	useBroker(t, conn)
	notify, events := collectNotify()
	sup := newSupervisor(notify)
	if _, err := sup.start(singBoxCore{}, socksConfig(nil)); err != nil {
		t.Fatal(err)
	}
	sup.mu.Lock()
	sup.want.raw = socksConfig(map[string]any{"test_behavior": "exitbeforebind", "test_log": "core refused"})
	sup.mu.Unlock()
	conn.watches <- tunReply{info: activeAt(2, 41002)}
	waitEvent(t, events, "child_exit", 10*time.Second)
	time.Sleep(200 * time.Millisecond)
	noChildExit(t, events)
	sup.mu.Lock()
	over := sup.want == nil
	sup.mu.Unlock()
	if !over {
		t.Error("the session outlived its core")
	}
}

// A gateway the core cannot be pointed at fails the start rather than run a
// core that would dial the blocked adapter.
func TestHelperStartGatewayRefused(t *testing.T) {
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	sup := newSupervisor(nil)
	sess := sup.newSession(singBoxCore{}, "", socksConfig(nil), 0)
	if err := sup.launch(sess, tunState{mode: tunThrough, gw: compile.Gateway{Port: 1}}, false); err == nil || !strings.Contains(err.Error(), "mode 3") {
		t.Errorf("a refused gateway: %v", err)
	}
}

// A launch whose session was stopped while its core spawned ends that core
// itself: the stop found nothing to stop.
func TestLaunchForAnEndedSession(t *testing.T) {
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	sup := newSupervisor(nil)
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	sess := sup.newSession(singBoxCore{}, os.Getenv("SINGBOX_BIN"), socksConfig(nil), port)
	if err := sup.launch(sess, tunState{}, false); !errors.Is(err, errSessionOver) {
		t.Fatalf("launch for no session: %v", err)
	}
	if sup.currentPort() != 0 {
		t.Error("the orphan runs")
	}
}

// A watch that reports after its session ended, or a state the core already
// serves, changes nothing.
func TestRetuneIgnoresStaleAndSameStates(t *testing.T) {
	sup := newSupervisor(nil)
	stale := newTUNFollower(dialTUN)
	sup.retune(stale, tunState{mode: tunThrough})
	f := newTUNFollower(dialTUN)
	sup.mu.Lock()
	sup.want, sup.follow = sup.newSession(singBoxCore{}, "", nil, 1), f
	sup.mu.Unlock()
	sup.retune(f, tunState{mode: tunDirect})
	if sup.currentPort() != 0 {
		t.Error("a same-state retune started a core")
	}
	sup.endSession(nil)
}

// The record is only as good as the registry: one that cannot be opened or
// written to costs a log line, not the browser's core.
// A machine with only the extension: the helper runs its core and says
// nothing about a registry no program reads.
func TestHelperWithoutTheCLISaysNothing(t *testing.T) {
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	prev := openRegistry
	t.Cleanup(func() { openRegistry = prev })
	openRegistry = func() (*observe.Registry, error) { return nil, errNoCLI }
	notify, events := collectNotify()
	sup := newSupervisor(notify)
	if _, err := sup.start(singBoxCore{}, socksConfig(nil)); err != nil {
		t.Fatal(err)
	}
	sup.stop()
	// Every event up to the core's exit, the start's log lines among them.
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-events:
			if m, ok := ev.payload.(map[string]any); ok && ev.name == "log" && strings.Contains(fmt.Sprint(m["line"]), "registry") {
				t.Fatalf("logged %q", m["line"])
			}
			if ev.name == "child_exit" {
				return
			}
		case <-deadline:
			t.Fatal("no child_exit")
		}
	}
}

func TestHelperWithoutARegistry(t *testing.T) {
	fastTUN(t)
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.11.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.11.0"))
	prev := openRegistry
	t.Cleanup(func() { openRegistry = prev })
	notify, events := collectNotify()

	openRegistry = func() (*observe.Registry, error) { return nil, errors.New("no home") }
	sup := newSupervisor(notify)
	if _, err := sup.start(singBoxCore{}, socksConfig(nil)); err != nil {
		t.Fatal(err)
	}
	waitLogLine(t, events, "session registry unavailable, no record written: no home", 5*time.Second)
	sup.stop()
	waitEvent(t, events, "child_exit", 5*time.Second)

	file := t.TempDir() + "/not-a-dir"
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	openRegistry = func() (*observe.Registry, error) { return observe.Open(file), nil }
	if _, err := sup.start(singBoxCore{}, socksConfig(nil)); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for found := false; !found; {
		select {
		case ev := <-events:
			if m, ok := ev.payload.(map[string]any); ok && ev.name == "log" && strings.HasPrefix(m["line"].(string), "session record not written") {
				found = true
			}
		case <-deadline:
			t.Fatal("no word of the unwritten record")
		}
	}
	sup.stop()
}

// The delay tester dials the way the running core does: through the gateway
// under mode 3.
func TestDelayDialsThroughTheGateway(t *testing.T) {
	withFakeSingBox(t, "1.13.0")
	sup := newSupervisor(nil)
	sup.mu.Lock()
	sup.applied = tunState{mode: tunThrough, gen: 1, gw: compile.Gateway{Port: 41001, User: testGW.User, Pass: testGW.Pass}}
	sup.mu.Unlock()
	if gw, ok := sup.tunGateway(); !ok || gw.Port != 41001 {
		t.Fatalf("tunGateway = %+v %v", gw, ok)
	}
	cfg := delayConfig("", map[string]any{"outbounds": []any{map[string]any{"type": "vless", "tag": "proxy-out", "test_delay": "ok"}}})
	if r, err := sup.delay(delayArgs{Config: cfg}); err != nil || r.MS != 42 {
		t.Fatalf("a delay under mode 3: %+v %v", r, err)
	}
}

// The helper pins the proxy server's address when 1.1.1.1 is silent from the
// adapter, but not under mode 3: there the core's resolvers dial through the
// gateway, and the helper's own lookup would only meet the capture.
func TestModeThreeStartPinsNoServerAddress(t *testing.T) {
	fastTUN(t)
	stashVersionCache(t)
	seedVersion(t, "sing-box", "1.13.0")
	t.Setenv("SINGBOX_BIN", fakeCoreBin(t, "1.13.0"))
	withLocalResolver(t, true)
	stubLookups(t, timedOut, systemAnswers("203.0.113.7"))

	direct := newSupervisor(nil)
	if _, err := direct.start(singBoxCore{}, json.RawMessage(pinnableConfig)); err != nil {
		t.Fatalf("start: %v", err)
	}
	if cfg := runningConfig(t, direct); !strings.Contains(cfg, serverHostsTag) {
		t.Fatalf("no pin without the capture:\n%s", cfg)
	}
	direct.stop()

	useBroker(t, newFakeTUNConn(tunReply{info: activeAt(1, 41001)}))
	sup := newSupervisor(nil)
	if _, err := sup.start(singBoxCore{}, json.RawMessage(pinnableConfig)); err != nil {
		t.Fatalf("start under mode 3: %v", err)
	}
	defer sup.stop()
	cfg := runningConfig(t, sup)
	if !strings.Contains(cfg, `"server_port": 41001`) || strings.Contains(cfg, serverHostsTag) || strings.Contains(cfg, "203.0.113.7") {
		t.Fatalf("mode 3 pinned the server or missed the gateway:\n%s", cfg)
	}
}
