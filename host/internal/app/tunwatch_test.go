package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// fakeBroker is a broker with a capture's state behind it, the way the real one
// keeps it: one phase and generation for every connection, a watch that waits
// for the generation to move, an owner whose lease ending restores, and a
// restart that kills every connection and comes back recovering the capture
// for its session.
type fakeBroker struct {
	mu      sync.Mutex
	phase   privileged.TUNPhase
	gen     uint64
	gw      privileged.Upstream
	session string // the session the capture is filed under
	owner   *brokerConn
	down    bool
	// refuse, when set, is what a start is answered with.
	refuse error
	conns  []*brokerConn
	wake   chan struct{}
	starts []brokerStart
}

// brokerStart is one tun.start the broker was asked for.
type brokerStart struct {
	session string
	spec    privileged.TUNSpec
	conn    int
}

func newFakeBroker() *fakeBroker {
	return &fakeBroker{phase: privileged.PhaseOff, gw: testGateway, wake: make(chan struct{})}
}

func (b *fakeBroker) Endpoint() string        { return "" }
func (b *fakeBroker) Trusted() (bool, string) { return true, "" }
func (b *fakeBroker) Dial() (BrokerConn, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down {
		return nil, errors.New("dial unix: no such file or directory")
	}
	c := &brokerConn{b: b, n: len(b.conns)}
	b.conns = append(b.conns, c)
	return c, nil
}

// bump moves the generation and wakes every watch; under mu.
func (b *fakeBroker) bump(p privileged.TUNPhase) {
	b.phase = p
	b.gen++
	close(b.wake)
	b.wake = make(chan struct{})
}

func (b *fakeBroker) info() privileged.TUNInfo {
	info := privileged.TUNInfo{Gen: b.gen, Phase: b.phase}
	if b.phase != privileged.PhaseOff {
		info.Gateway = b.gw
	}
	if b.phase == privileged.PhaseActive {
		info.Interface = "utun7"
	}
	return info
}

// restart is the broker crashing and coming back: every connection is gone,
// and an active capture waits, recovering, for its session. up says whether
// the restarted broker is listening yet.
func (b *fakeBroker) restart(up bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		c.dead = true
	}
	b.owner = nil
	b.down = !up
	if b.phase == privileged.PhaseActive || b.phase == privileged.PhaseBlocked {
		b.bump(privileged.PhaseRecovering)
	}
}

// set changes the capture's phase, as the broker itself would (a grace end, a
// crash of the capture).
func (b *fakeBroker) set(p privileged.TUNPhase) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bump(p)
}

func (b *fakeBroker) setDown(down bool) {
	b.mu.Lock()
	b.down = down
	b.mu.Unlock()
}

func (b *fakeBroker) startsSeen() []brokerStart {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]brokerStart(nil), b.starts...)
}

func (b *fakeBroker) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.conns)
}

func (b *fakeBroker) conn(i int) *brokerConn {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conns[i]
}

func (b *fakeBroker) state() privileged.TUNInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.info()
}

// brokerConn is one connection to the fake broker.
type brokerConn struct {
	b       *fakeBroker
	n       int
	session string
	dead    bool
	closed  bool
	ops     []string
}

func (c *brokerConn) op(name string) error {
	c.ops = append(c.ops, name)
	if c.dead || c.closed {
		return io.EOF
	}
	return nil
}

func (c *brokerConn) calls() string {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	return strings.Join(c.ops, ",")
}

func (c *brokerConn) SetSession(id string) {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	c.session = id
	c.ops = append(c.ops, "session")
}

func (c *brokerConn) AcquireScope(string, privileged.ScopeSpec) error {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if err := c.op("acquire"); err != nil {
		return err
	}
	if c.b.owner != nil && c.b.owner != c {
		return &privileged.Error{Code: privileged.CodeScopeHeld, Message: "scope is leased by another owner"}
	}
	c.b.owner = c
	return nil
}

// ReleaseScope is the owner leaving: a capture it held is restored.
func (c *brokerConn) ReleaseScope(string) error {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if err := c.op("release"); err != nil {
		return err
	}
	if c.b.owner == c {
		c.b.owner = nil
		if c.b.phase != privileged.PhaseOff && c.b.phase != privileged.PhaseRecovering {
			c.b.bump(privileged.PhaseOff)
		}
	}
	return nil
}

// StartTUN raises a capture from nothing, or resumes the one recovering for
// this session; a refused resume leaves it blocked under this owner.
func (c *brokerConn) StartTUN(_ string, spec privileged.TUNSpec) (privileged.TUNInfo, error) {
	b := c.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := c.op("start"); err != nil {
		return privileged.TUNInfo{}, err
	}
	b.starts = append(b.starts, brokerStart{session: c.session, spec: spec, conn: c.n})
	switch b.phase {
	case privileged.PhaseOff:
		b.session = c.session
	case privileged.PhaseRecovering:
		if c.session != b.session {
			return privileged.TUNInfo{}, &privileged.Error{Code: privileged.CodeInternal, Message: "the capture belongs to another session"}
		}
	}
	if b.refuse != nil {
		b.bump(privileged.PhaseBlocked)
		return privileged.TUNInfo{}, b.refuse
	}
	b.bump(privileged.PhaseActive)
	return b.info(), nil
}

func (c *brokerConn) StopTUN(string) error {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if err := c.op("stop"); err != nil {
		return err
	}
	if c.b.phase != privileged.PhaseOff {
		c.b.bump(privileged.PhaseOff)
	}
	return nil
}

func (c *brokerConn) TUNGateway() (privileged.TUNInfo, error) {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if err := c.op("gateway"); err != nil {
		return privileged.TUNInfo{}, err
	}
	if c.b.phase == privileged.PhaseOff {
		return privileged.TUNInfo{}, &privileged.Error{Code: privileged.CodeNoTUN, Message: "no capture is up"}
	}
	return c.b.info(), nil
}

// WatchTUN waits for the generation to pass since, the wait to run out, or
// the connection to go.
func (c *brokerConn) WatchTUN(since uint64, wait time.Duration) (privileged.TUNInfo, error) {
	deadline := time.Now().Add(wait)
	for {
		c.b.mu.Lock()
		if err := c.op("watch"); err != nil {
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

func (c *brokerConn) Recover() (privileged.RecoveryReport, error) {
	return privileged.RecoveryReport{}, nil
}

// Close ends the connection; an owner's going restores, as the real broker's
// does on EOF.
func (c *brokerConn) Close() error {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	c.ops = append(c.ops, "close")
	if !c.closed && !c.dead && c.b.owner == c {
		c.b.owner = nil
		if c.b.phase != privileged.PhaseOff && c.b.phase != privileged.PhaseRecovering {
			c.b.bump(privileged.PhaseOff)
		}
	}
	c.closed = true
	// A watch waiting on this connection is woken by any change.
	close(c.b.wake)
	c.b.wake = make(chan struct{})
	return nil
}

// watching turns the session watchers on, with waits short enough for a test.
func watching(t *testing.T) {
	t.Helper()
	oldOn, oldWait, oldBack, oldPace := tunWatchOn, tunWatchWait, tunWatchBackoff, tunWatchPace
	tunWatchOn, tunWatchWait, tunWatchBackoff, tunWatchPace = true, 200*time.Millisecond, 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { tunWatchOn, tunWatchWait, tunWatchBackoff, tunWatchPace = oldOn, oldWait, oldBack, oldPace })
}

// upWatched starts a mode-3 session, with its watcher, against a fake broker.
func upWatched(t *testing.T) (*App, *fakeBroker, *Running) {
	t.Helper()
	watching(t)
	noSleep(t, nil)
	a, _ := upApp(t, "sing-box")
	b := newFakeBroker()
	a.Broker = b
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	r, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if err != nil {
		t.Fatalf("mode-3 up: %v", err)
	}
	t.Cleanup(func() { r.Stop(context.Background()) })
	// The watcher is watching before the test moves the broker, so what it
	// meets is the same every run.
	eventually(t, "the watcher is watching", func() bool {
		return b.count() == 2 && strings.Contains(b.conn(1).calls(), "watch")
	})
	return a, b, r
}

// eventually waits for cond, failing with what after five seconds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// §5 "broker crash, owner alive", with no interface at all — `noctis up
// --system 3`: the session's own watcher hears the restarted broker recovering
// the capture and takes the session back with the same session id and the same
// spec, upstream included, and the lease moves to the new connection.
func TestWatcherResumesAfterABrokerRestart(t *testing.T) {
	a, b, r := upWatched(t)
	first := b.startsSeen()
	if len(first) != 1 || first[0].session != r.ID {
		t.Fatalf("raised %+v", first)
	}
	b.restart(false)
	time.Sleep(30 * time.Millisecond) // the watcher finds nobody there for a while
	b.setDown(false)
	eventually(t, "the capture resumed", func() bool { return b.state().Phase == privileged.PhaseActive })
	starts := b.startsSeen()
	if len(starts) != 2 || starts[1].session != r.ID || starts[1].spec != first[0].spec {
		t.Fatalf("resumed %+v after %+v", starts, first)
	}
	lease := r.tun.connNow().(*brokerConn)
	if lease.n != starts[1].conn || lease.calls() != "session,gateway,acquire,start" {
		t.Fatalf("lease on conn %d (%s), resume on %d", lease.n, lease.calls(), starts[1].conn)
	}
	eventually(t, "the watcher heard it", func() bool {
		w, ok := a.TUNWatched()
		return ok && w.Info.Phase == privileged.PhaseActive && w.Err == nil && !w.Ended
	})
	if w, _ := a.TUNWatched(); w.Info.Gateway != (privileged.Upstream{}) {
		t.Errorf("the watcher kept the gateway's credentials: %+v", w.Info)
	}
	// The session's end is a restore on the connection it now holds.
	r.Stop(context.Background())
	if got := lease.calls(); got != "session,gateway,acquire,start,stop,release,close" {
		t.Errorf("teardown after a resume = %s", got)
	}
	if done, err := a.TUNReleased(); !done || err != nil {
		t.Errorf("released = %v, %v", done, err)
	}
	if _, ok := a.TUNWatched(); ok {
		t.Error("a stopped session still reports a watch")
	}
}

// F6: the reconnect never raises a capture. A broker that comes back with the
// capture already restored — its grace ran out — is the capture ended: the
// session is told, once, and nothing is started or leased.
func TestWatcherSeesTheCaptureEnded(t *testing.T) {
	a, b, r := upWatched(t)
	ended := r.TUNEnded()
	b.restart(false)
	b.mu.Lock()
	b.bump(privileged.PhaseOff) // the grace ran out before the session got there
	b.down = false
	b.mu.Unlock()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the end was never told")
	}
	w, _ := a.TUNWatched()
	if !w.Ended || w.Info.Phase != privileged.PhaseOff {
		t.Errorf("watch = %+v", w)
	}
	if len(b.startsSeen()) != 1 {
		t.Errorf("the reconnect raised a capture: %+v", b.startsSeen())
	}
	for i := 1; i < b.count(); i++ {
		if c := b.conn(i); strings.Contains(c.calls(), "acquire") {
			t.Errorf("conn %d leased the scope: %s", c.n, c.calls())
		}
	}
}

// A broker that says recovering on the watch but holds no capture by the time
// the reconnect reads it — its grace ran out in between — is the capture ended
// too: said once, and nothing is raised.
func TestWatcherSeesTheCaptureEndDuringAReconnect(t *testing.T) {
	watching(t)
	a, link, r := upCounted(t)
	noSleep(t, nil)
	ended := r.TUNEnded()
	eventually(t, "the watcher dialled", func() bool { return link.count() == 2 })
	link.set(nil, func(c *recordingConn) {
		c.watch = privileged.TUNInfo{Gen: 2, Phase: privileged.PhaseRecovering, Gateway: testGateway}
		c.gwErr = &privileged.Error{Code: privileged.CodeNoTUN}
	})
	// The watcher's first connection goes with the old broker; the next one
	// hears recovering.
	old := link.conn(1)
	old.mu.Lock()
	old.watchErr = errors.New("eof")
	old.mu.Unlock()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the end was never told")
	}
	if w, _ := a.TUNWatched(); !errors.Is(w.Err, errCaptureEnded) || !w.Ended {
		t.Errorf("watch = %+v", w)
	}
	for i := 1; i < link.count(); i++ {
		if strings.Contains(link.conn(i).calls(), "start") {
			t.Errorf("conn %d raised a capture: %s", i, link.conn(i).calls())
		}
	}
}

// A recovering capture the session cannot get back — the broker gone for good
// — is reported as the reconnect's error, so an interface can say why it is
// still waiting.
func TestWatcherReportsAFailedReconnect(t *testing.T) {
	a, b, _ := upWatched(t)
	b.restart(true)
	b.mu.Lock()
	b.gw = privileged.Upstream{Port: 41000, User: testGateway.User, Pass: testGateway.Pass}
	b.mu.Unlock()
	eventually(t, "the failure was kept", func() bool {
		w, _ := a.TUNWatched()
		return errors.Is(w.Err, errNotResumable) && w.Info.Phase == privileged.PhaseRecovering
	})
	if len(b.startsSeen()) != 1 {
		t.Errorf("a capture behind another gateway was resumed: %+v", b.startsSeen())
	}
}

// A capture that ends while a restore of the session's own is under way is the
// restore's: never told as ended, and never taken back while it runs.
func TestWatcherLeavesAnEndToItsRestore(t *testing.T) {
	a, b, r := upWatched(t)
	ended := r.TUNEnded()
	if err := a.RestoreTUN(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
		t.Fatal("a restore of the session's own was told as an end")
	default:
	}
	if b.state().Phase != privileged.PhaseOff {
		t.Errorf("phase after the restore = %s", b.state().Phase)
	}
	// The watcher of a restore under way does not take the session back.
	w := newTUNWatcher(privileged.TUNInfo{})
	w.restoring(true)
	if !w.inRestore() {
		t.Error("restoring not kept")
	}
}

// The interface's watch, for the session's own capture, is the watcher's: it
// waits for what the watcher hears, opens no connection of its own, and wakes
// on a change that is not a generation (a reconnect's error).
func TestWatchTUNReadsTheWatcher(t *testing.T) {
	a, b, _ := upWatched(t)
	eventually(t, "the watcher dialled", func() bool { return b.count() == 2 })
	gen := b.state().Gen
	if info, err := a.WatchTUN(0, time.Hour); err != nil || info.Gen != gen {
		t.Fatalf("a watch from before the session = %+v, %v", info, err)
	}
	start := time.Now()
	info, err := a.WatchTUN(gen, 30*time.Millisecond)
	if err != nil || info.Phase != privileged.PhaseActive || time.Since(start) < 25*time.Millisecond {
		t.Fatalf("an unchanged watch = %+v, %v after %v", info, err, time.Since(start))
	}
	go b.set(privileged.PhaseBlocked)
	info, err = a.WatchTUN(gen, 5*time.Second)
	if err != nil || info.Phase != privileged.PhaseBlocked || info.Gen <= gen || info.Gateway != (privileged.Upstream{}) {
		t.Fatalf("a watch across a block = %+v, %v", info, err)
	}
	if b.count() != 2 {
		t.Errorf("the interface's watch dialled: %d connections", b.count())
	}
	_, tl := a.tunSession()
	done := make(chan privileged.TUNInfo)
	go func() { done <- tl.watch.wait(info.Gen, 5*time.Second) }()
	time.Sleep(10 * time.Millisecond)
	tl.watch.failed(errors.New("no answer"))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a recorded failure did not wake the watch")
	}
	// An older answer does not overwrite a newer one.
	tl.watch.heard(privileged.TUNInfo{Gen: 1, Phase: privileged.PhaseActive})
	if w, _ := a.TUNWatched(); w.Info.Phase != privileged.PhaseBlocked {
		t.Errorf("an old answer replaced a newer: %+v", w.Info)
	}
}

// A watcher stopped while it waits out a back-off, or while a watch is
// dialling, returns at once; one stopped twice is a no-op.
func TestWatcherStops(t *testing.T) {
	a, b, r := upWatched(t)
	_, tl := a.tunSession()
	b.setDown(true)
	b.restart(false)
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	r.Stop(context.Background())
	if time.Since(start) > 2*time.Second {
		t.Errorf("stopping the watcher took %v", time.Since(start))
	}
	tl.watch.stop()
	var nilWatch *tunWatcher
	nilWatch.stop()
	nilWatch.heard(privileged.TUNInfo{})
	nilWatch.restoring(true)
	if _, err := tl.watch.watchConn(b); !errors.Is(err, errWatcherStopped) {
		t.Errorf("a stopped watcher dialled: %v", err)
	}
	// A dial that lands after the stop is let go.
	w := newTUNWatcher(privileged.TUNInfo{})
	close(w.done)
	link := stopDuringDial{w: w, inner: b}
	b.setDown(false)
	if _, err := w.watchConn(link); !errors.Is(err, errWatcherStopped) {
		t.Errorf("a dial racing the stop = %v", err)
	}
}

// stopDuringDial stops the watcher while its connection is being dialled.
type stopDuringDial struct {
	w     *tunWatcher
	inner BrokerLink
}

func (l stopDuringDial) Endpoint() string        { return "" }
func (l stopDuringDial) Trusted() (bool, string) { return true, "" }
func (l stopDuringDial) Dial() (BrokerConn, error) {
	c, err := l.inner.Dial()
	l.w.stop()
	return c, err
}

// The release of a session whose lease connection has failed — the broker
// restarted — asks the stop on a fresh connection rather than leaving the
// network blocked until the grace runs out; one with no broker at all says so.
func TestReleaseOverAFailedLease(t *testing.T) {
	a, b, r := upWatched(t)
	_, tl := a.tunSession()
	tl.watch.stop() // the restart is not taken back here
	b.restart(true)
	r.Stop(context.Background())
	if b.state().Phase != privileged.PhaseOff {
		t.Fatalf("phase after the release = %s", b.state().Phase)
	}
	last := b.conn(b.count() - 1)
	if got := last.calls(); got != "session,gateway,acquire,stop,release,close" {
		t.Errorf("release over a failed lease = %s", got)
	}
	if done, err := a.TUNReleased(); !done || err != nil {
		t.Errorf("released = %v %v", done, err)
	}

	a2, b2, r2 := upWatched(t)
	_, tl2 := a2.tunSession()
	tl2.watch.stop()
	b2.restart(false)
	r2.Stop(context.Background())
	if done, err := a2.TUNReleased(); !done || !errors.Is(err, ErrTUNUnavailable) {
		t.Errorf("released with no broker = %v %v", done, err)
	}
}

// `noctis run` in mode 3 hears the capture end under its command, once, as an
// event, and the command is left to run to its end.
func TestRunTellsACaptureEnded(t *testing.T) {
	a, b, _ := upWatched(t)
	// upWatched's own session is in the way of a second mode-3 session.
	_, own := a.tunSession()
	a.tunRun.Stop(context.Background())
	if own == nil || b.state().Phase != privileged.PhaseOff {
		t.Fatal("the first session did not let go")
	}
	var mu sync.Mutex
	var ended int
	res, err := a.Run(context.Background(), RunInput{
		UpInput: UpInput{Ref: "Frankfurt", SystemMode: 3},
		Command: command(t, []string{"/bin/sleep", "1"}, "sleep", "1"),
	}, func(*Running) { go b.set(privileged.PhaseOff) }, func(ev any) {
		if _, ok := ev.(TUNEnded); ok {
			mu.Lock()
			ended++
			mu.Unlock()
		}
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("run = %+v, %v", res, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if ended != 1 {
		t.Errorf("the end was told %d times", ended)
	}
}

// The watcher's ways out, each on its own: a session that is gone by the time
// a reconnect looks for it; a recovering answer while a restore runs, which
// takes nothing back; a stop while a watch was out; a stop during the pace
// between two unchanged answers. A Running outside mode 3 has no end to tell.
func TestWatcherWaysOut(t *testing.T) {
	watching(t)
	noSleep(t, nil)
	recoveringLink := func() *countingLink {
		return &countingLink{make: func() *recordingConn {
			return &recordingConn{watch: privileged.TUNInfo{Gen: 5, Phase: privileged.PhaseRecovering, Gateway: testGateway}}
		}}
	}

	// No session in this app: the reconnect finds nothing to take back.
	a := testApp(t)
	link := recoveringLink()
	a.Broker = link
	w := newTUNWatcher(privileged.TUNInfo{Gen: 1})
	tl := &tunLease{conn: &recordingConn{}, watch: w}
	done := make(chan struct{})
	go func() { a.watchLease(nil, tl, w); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher kept going with no session")
	}

	// A restore under way: recovering is heard, nothing is taken back, and
	// the unchanged answers are paced until the stop.
	a2 := testApp(t)
	link2 := recoveringLink()
	a2.Broker = link2
	w2 := newTUNWatcher(privileged.TUNInfo{Gen: 1})
	w2.restoring(true)
	tl2 := &tunLease{conn: &recordingConn{}, watch: w2}
	go a2.watchLease(nil, tl2, w2)
	eventually(t, "recovering was heard", func() bool { return w2.snapshot().Info.Phase == privileged.PhaseRecovering })
	time.Sleep(20 * time.Millisecond)
	w2.stop()
	if link2.count() != 1 {
		t.Errorf("a restore under way was taken back: %d connections", link2.count())
	}

	// A stop while a watch is out is seen as soon as the watch returns.
	a3 := testApp(t)
	w3 := newTUNWatcher(privileged.TUNInfo{Gen: 1})
	a3.Broker = &countingLink{make: func() *recordingConn { return &recordingConn{} }}
	a3.Broker = stopOnWatch{w: w3, inner: a3.Broker}
	tl3 := &tunLease{conn: &recordingConn{}, watch: w3}
	done3 := make(chan struct{})
	go func() { a3.watchLease(nil, tl3, w3); close(done3) }()
	select {
	case <-done3:
	case <-time.After(5 * time.Second):
		t.Fatal("a stop during a watch was not seen")
	}

	// A watcher already stopped when its loop comes round dials nothing.
	w6 := newTUNWatcher(privileged.TUNInfo{Gen: 1})
	w6.closed = true
	link6 := recoveringLink()
	a3.Broker = link6
	a3.watchLease(nil, &tunLease{conn: &recordingConn{}, watch: w6}, w6)
	if link6.count() != 0 {
		t.Errorf("a stopped watcher dialled %d times", link6.count())
	}

	// A watch waiting on the watcher returns when the watcher stops.
	w4 := newTUNWatcher(privileged.TUNInfo{Gen: 1})
	close(w4.done)
	got := make(chan privileged.TUNInfo)
	go func() { got <- w4.wait(1, time.Hour) }()
	time.Sleep(10 * time.Millisecond)
	w4.stop()
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("a wait outlived its watcher")
	}

	// Forgetting a connection that is no longer the watcher's closes it and
	// leaves the current one alone.
	w5 := newTUNWatcher(privileged.TUNInfo{})
	cur, stranger := &recordingConn{}, &recordingConn{}
	w5.conn = cur
	w5.forget(stranger)
	if w5.conn != BrokerConn(cur) || stranger.calls() != "close" {
		t.Errorf("forget took the wrong connection: %v", w5.conn)
	}

	if (&Running{}).TUNEnded() != nil {
		t.Error("a Running with no app has an end to tell")
	}
	if (&Running{app: testApp(t)}).TUNEnded() != nil {
		t.Error("a Running outside mode 3 has an end to tell")
	}
}

// stopOnWatch stops the watcher as its watch connection answers, the way a
// session's Stop lands while a watch is out.
type stopOnWatch struct {
	w     *tunWatcher
	inner BrokerLink
}

func (l stopOnWatch) Endpoint() string        { return "" }
func (l stopOnWatch) Trusted() (bool, string) { return true, "" }
func (l stopOnWatch) Dial() (BrokerConn, error) {
	c, err := l.inner.Dial()
	if err != nil {
		return nil, err
	}
	return watchThenStop{BrokerConn: c, w: l.w}, nil
}

type watchThenStop struct {
	BrokerConn
	w *tunWatcher
}

func (c watchThenStop) WatchTUN(since uint64, wait time.Duration) (privileged.TUNInfo, error) {
	go c.w.stop()
	<-c.w.quit
	return privileged.TUNInfo{Gen: since + 1, Phase: privileged.PhaseActive}, nil
}

// TUNChanges hands a foreground command the phase the watcher heard and a
// channel that closes on the next change; outside mode 3 the channel is nil.
func TestTUNChangesFollowsThePhase(t *testing.T) {
	if _, ch := (&Running{}).TUNChanges(); ch != nil {
		t.Error("a Running with no app has changes to follow")
	}
	if _, ch := (&Running{app: testApp(t)}).TUNChanges(); ch != nil {
		t.Error("a Running outside mode 3 has changes to follow")
	}
	_, b, r := upWatched(t)
	st, ch := r.TUNChanges()
	if ch == nil || st.Info.Phase != privileged.PhaseActive {
		t.Fatalf("at start: %+v, %v", st, ch)
	}
	b.mu.Lock()
	b.bump(privileged.PhaseBlocked)
	b.mu.Unlock()
	deadline := time.After(5 * time.Second)
	for st.Info.Phase != privileged.PhaseBlocked {
		select {
		case <-ch:
			st, ch = r.TUNChanges()
		case <-deadline:
			t.Fatalf("the block never reached the watcher: %+v", st)
		}
	}
	if st.Info.Gateway != (privileged.Upstream{}) {
		t.Errorf("the change carries the gateway's credentials: %+v", st.Info)
	}
}
