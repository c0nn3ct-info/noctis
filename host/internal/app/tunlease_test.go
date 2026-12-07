package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// countingLink hands out a fresh recordingConn per dial, so a test can see which
// connection a call went over. next, when set, adjusts each new one.
type countingLink struct {
	mu    sync.Mutex
	conns []*recordingConn
	make  func() *recordingConn
	next  func(*recordingConn)
	err   error
}

func (l *countingLink) Endpoint() string        { return "" }
func (l *countingLink) Trusted() (bool, string) { return true, "" }
func (l *countingLink) Dial() (BrokerConn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return nil, l.err
	}
	c := l.make()
	if l.next != nil {
		l.next(c)
	}
	l.conns = append(l.conns, c)
	return c, nil
}

func (l *countingLink) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.conns)
}

func (l *countingLink) conn(i int) *recordingConn {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.conns[i]
}

func (l *countingLink) set(err error, next func(*recordingConn)) {
	l.mu.Lock()
	l.err, l.next = err, next
	l.mu.Unlock()
}

// recovering is a broker that restarted with the session's capture in its
// journal, as tun.gateway reads it.
var recovering = privileged.TUNInfo{Gateway: testGateway, Gen: 2, Phase: privileged.PhaseRecovering}

// upCounted starts a mode-3 session over a countingLink whose every connection
// raises the capture with testGateway, and reads it as recovering for that
// gateway; connection 0 is the lease's.
func upCounted(t *testing.T) (*App, *countingLink, *Running) {
	t.Helper()
	a, _ := upApp(t, "sing-box")
	link := &countingLink{make: func() *recordingConn {
		return &recordingConn{info: privileged.TUNInfo{Interface: "utun7", Gateway: testGateway, Gen: 1, Phase: privileged.PhaseActive}, gw: recovering}
	}}
	a.Broker = link
	if _, err := a.SelectServer("Frankfurt"); err != nil {
		t.Fatal(err)
	}
	r, err := a.Up(context.Background(), UpInput{SystemMode: 3})
	if err != nil {
		t.Fatalf("mode-3 up: %v", err)
	}
	t.Cleanup(func() { r.Stop(context.Background()) })
	return a, link, r
}

// noSleep replaces the reconnect's waits with a record of them; during, when
// set, runs at each.
func noSleep(t *testing.T, during func()) func() []time.Duration {
	t.Helper()
	var mu sync.Mutex
	var waits []time.Duration
	old := tunSleep
	tunSleep = func(d time.Duration, _ <-chan struct{}) bool {
		mu.Lock()
		waits = append(waits, d)
		mu.Unlock()
		if during != nil {
			during()
		}
		return true
	}
	t.Cleanup(func() { tunSleep = old })
	return func() []time.Duration {
		mu.Lock()
		defer mu.Unlock()
		out := waits
		waits = nil
		return out
	}
}

// The real wait between reconnects ends early when its watcher stops.
func TestTUNSleepEndsOnQuit(t *testing.T) {
	quit := make(chan struct{})
	if !tunSleep(0, quit) || !tunSleep(time.Millisecond, quit) {
		t.Fatal("a wait that ran out reported a stop")
	}
	close(quit)
	start := time.Now()
	if tunSleep(time.Hour, quit) || time.Since(start) > time.Second {
		t.Fatal("a stop did not end the wait")
	}
}

// The state is read on a connection of its own even while a session holds a
// lease, so no read ever puts a deadline on the lease's connection; and the
// gateway's credentials never leave the app: the interface has no use for
// them, and a frame is no place for a secret. A read that fails leaves the
// lease as it was.
func TestTUNStateNeverTouchesTheLease(t *testing.T) {
	a, link, r := upCounted(t)
	lease := link.conn(0)
	link.set(nil, func(c *recordingConn) {
		c.gw = privileged.TUNInfo{Interface: "utun7", Gateway: testGateway, Gen: 4, Phase: privileged.PhaseBlocked}
	})
	info, err := a.TUNState()
	if err != nil {
		t.Fatal(err)
	}
	if info.Phase != privileged.PhaseBlocked || info.Gen != 4 || info.Interface != "utun7" {
		t.Errorf("state = %+v", info)
	}
	if info.Gateway != (privileged.Upstream{}) {
		t.Errorf("the gateway's credentials reached the caller: %+v", info.Gateway)
	}
	if link.count() != 2 || link.conn(1).calls() != "gateway,close" {
		t.Errorf("state read on %d connections", link.count())
	}
	// A broker that does not answer the read is an error, and the lease is
	// untouched and still works.
	link.set(nil, func(c *recordingConn) { c.gwErr = errors.New("broker hung") })
	if _, err := a.TUNState(); err == nil || !strings.Contains(err.Error(), "broker hung") {
		t.Errorf("state error = %v", err)
	}
	if got := lease.calls(); got != "session,acquire,start" {
		t.Errorf("a state read reached the lease: %s", got)
	}
	if err := a.RetryTUN(); err != nil || lease.calls() != "session,acquire,start,start" || r.tun.connNow() != BrokerConn(lease) {
		t.Errorf("the lease after a failed read: %v, %s", err, lease.calls())
	}
}

// A lease connection that fails is taken back to the broker: a fresh
// connection reads the capture first, and only one recovering behind the
// session's gateway is resumed — the scope leased again, and tun.start with
// the same session id and the same spec, what the broker's grace resume
// matches on. The lease moves to the new connection, and the old one is let go.
func TestLeaseReconnectsAfterABrokerRestart(t *testing.T) {
	a, link, r := upCounted(t)
	waits := noSleep(t, nil)
	lease := link.conn(0)
	first := lease.spec
	lease.startErr = errors.New("write: broken pipe")
	if err := a.RetryTUN(); err != nil {
		t.Fatalf("retry over a broken lease: %v", err)
	}
	fresh := link.conn(1)
	if got := fresh.calls(); got != "session,gateway,acquire,start" {
		t.Errorf("reconnect calls = %s", got)
	}
	if fresh.session != r.ID || fresh.spec != first {
		t.Errorf("the reconnect asked for another session: %q %+v", fresh.session, fresh.spec)
	}
	if r.tun.connNow() != BrokerConn(fresh) || !strings.HasSuffix(lease.calls(), "close") {
		t.Errorf("the lease did not move: old %s", lease.calls())
	}
	if got := waits(); fmt.Sprint(got) != "[0s]" {
		t.Errorf("waits = %v", got)
	}
	// A stale connection means another call already took the session back.
	if err := a.reconnectTUN(lease, nil); err != nil || r.tun.connNow() != BrokerConn(fresh) {
		t.Errorf("a stale reconnect = %v", err)
	}
	// The session's end puts the capture back on the connection it now holds.
	r.Stop(context.Background())
	if got := fresh.calls(); got != "session,gateway,acquire,start,stop,release,close" {
		t.Errorf("teardown after a reconnect = %s", got)
	}
	if err := a.reconnectTUN(fresh, nil); !errors.Is(err, ErrNoTUNSession) {
		t.Errorf("reconnect with no session = %v", err)
	}
}

// A broker that is not back yet is tried again at once, then after one, two
// and four seconds, and then given up on; a refusal the broker gave is final.
func TestLeaseReconnectBacksOff(t *testing.T) {
	a, link, r := upCounted(t)
	waits := noSleep(t, nil)
	link.conn(0).startErr = errors.New("eof")
	link.set(errors.New("no socket"), nil)
	if err := a.RetryTUN(); !errors.Is(err, ErrTUNUnavailable) || !strings.Contains(err.Error(), "no socket") {
		t.Errorf("reconnect with no broker = %v", err)
	}
	if got := waits(); fmt.Sprint(got) != "[0s 1s 2s 4s]" {
		t.Errorf("waits = %v", got)
	}
	// A read of the capture that fails is the broker not being back either.
	link.set(nil, func(c *recordingConn) { c.gwErr = errors.New("eof") })
	if err := a.RetryTUN(); !errors.Is(err, ErrTUNUnavailable) || len(waits()) != 4 {
		t.Errorf("reconnect whose read fails = %v", err)
	}
	link.set(nil, func(c *recordingConn) { c.acquireErr = &privileged.Error{Code: privileged.CodeScopeHeld} })
	if err := a.RetryTUN(); !errors.Is(err, ErrTUNUnavailable) {
		t.Errorf("a refused reconnect = %v", err)
	}
	if got := waits(); len(got) != 1 {
		t.Errorf("a refusal was tried again: %v", got)
	}
	// A capture that comes back with another gateway is not this session's,
	// and is taken down again.
	link.set(nil, func(c *recordingConn) {
		c.info.Gateway = privileged.Upstream{Port: 41000, User: testGateway.User, Pass: testGateway.Pass}
	})
	if err := a.RetryTUN(); !errors.Is(err, ErrTUNUnavailable) || !strings.Contains(err.Error(), "another gateway") {
		t.Errorf("a moved gateway = %v", err)
	}
	if got := link.conn(link.count() - 1).calls(); got != "session,gateway,acquire,start,stop,release,close" {
		t.Errorf("a moved gateway was kept: %s", got)
	}
	// A start that fails on the wire gives the scope back.
	link.set(nil, func(c *recordingConn) { c.startErr = errors.New("eof") })
	if err := a.RetryTUN(); !errors.Is(err, ErrTUNUnavailable) {
		t.Errorf("a resume lost on the wire = %v", err)
	}
	if got := link.conn(link.count() - 1).calls(); got != "session,gateway,acquire,start,release,close" {
		t.Errorf("a resume lost on the wire kept the scope: %s", got)
	}
	if r.tun.connNow() != BrokerConn(link.conn(0)) {
		t.Error("a failed reconnect moved the lease")
	}
}

// F6: the reconnect path never raises a fresh capture. It reads the capture on
// the new connection first, and resumes only one that is recovering behind the
// session's own gateway. No capture, or an off one, is the capture ended; one
// active, blocked or behind another gateway is not this session's to resume.
// Each is final, and none leases the scope or asks tun.start.
func TestReconnectNeverRaisesAFreshCapture(t *testing.T) {
	other := privileged.Upstream{Port: 41000, User: testGateway.User, Pass: testGateway.Pass}
	for name, c := range map[string]struct {
		gw    privileged.TUNInfo
		gwErr error
		want  error
	}{
		"no capture":      {gwErr: &privileged.Error{Code: privileged.CodeNoTUN}, want: errCaptureEnded},
		"off":             {gw: privileged.TUNInfo{Phase: privileged.PhaseOff}, want: errCaptureEnded},
		"active":          {gw: privileged.TUNInfo{Gateway: testGateway, Phase: privileged.PhaseActive}, want: errNotResumable},
		"blocked":         {gw: privileged.TUNInfo{Gateway: testGateway, Phase: privileged.PhaseBlocked}, want: errNotResumable},
		"another gateway": {gw: privileged.TUNInfo{Gateway: other, Phase: privileged.PhaseRecovering}, want: errNotResumable},
	} {
		t.Run(name, func(t *testing.T) {
			a, link, r := upCounted(t)
			waits := noSleep(t, nil)
			link.conn(0).startErr = errors.New("eof")
			link.set(nil, func(rc *recordingConn) { rc.gw, rc.gwErr = c.gw, c.gwErr })
			err := a.RetryTUN()
			if !errors.Is(err, c.want) || transport(err) {
				t.Fatalf("reconnect = %v, want %v", err, c.want)
			}
			if got := link.conn(1).calls(); got != "session,gateway,close" || link.count() != 2 || len(waits()) != 1 {
				t.Errorf("the reconnect went further: %s, %d connections", got, link.count())
			}
			if r.tun.connNow() != BrokerConn(link.conn(0)) {
				t.Error("the lease moved")
			}
		})
	}
}

// I1, the app's half: a resume the broker refused once the session had leased
// the scope again leaves the capture blocked under this session. The new
// connection becomes the lease's: letting it go would be the owner leaving,
// which restores. The session can then retry or restore, and its end is the
// restore on that connection.
func TestRefusedResumeKeepsTheLease(t *testing.T) {
	a, link, r := upCounted(t)
	noSleep(t, nil)
	link.conn(0).startErr = errors.New("eof")
	link.set(nil, func(c *recordingConn) { c.startErr = restoreFailed })
	err := a.RetryTUN()
	if !errors.Is(err, privileged.ErrRestoreFailed) || !errors.Is(err, ErrTUNUnavailable) {
		t.Fatalf("a refused resume = %v", err)
	}
	fresh := link.conn(1)
	if got := fresh.calls(); got != "session,gateway,acquire,start" || r.tun.connNow() != BrokerConn(fresh) {
		t.Fatalf("the refused resume's connection was let go: %s", got)
	}
	if r.tun.info.Gateway != testGateway {
		t.Errorf("a refusal replaced the lease's answer: %+v", r.tun.info)
	}
	r.Stop(context.Background())
	if got := fresh.calls(); got != "session,gateway,acquire,start,stop,release,close" {
		t.Errorf("teardown after a refused resume = %s", got)
	}
}

// A session that stops while its reconnect runs gets nothing back: what the
// reconnect raised is taken down again.
func TestLeaseReconnectAfterTheSessionStopped(t *testing.T) {
	a, link, r := upCounted(t)
	var once sync.Once
	noSleep(t, func() { once.Do(func() { r.Stop(context.Background()) }) })
	link.conn(0).startErr = errors.New("eof")
	if err := a.RetryTUN(); !errors.Is(err, ErrNoTUNSession) {
		t.Errorf("reconnect for a stopped session = %v", err)
	}
	if got := link.conn(link.count() - 1).calls(); got != "session,gateway,acquire,start,stop,release,close" {
		t.Errorf("the stopped session's capture was kept: %s", got)
	}
	// A reconnect whose wait is cut short by its watcher's stop gives up.
	a2, link2, _ := upCounted(t)
	old := tunSleep
	tunSleep = func(time.Duration, <-chan struct{}) bool { return false }
	t.Cleanup(func() { tunSleep = old })
	if err := a2.reconnectTUN(link2.conn(0), nil); !errors.Is(err, ErrNoTUNSession) || link2.count() != 1 {
		t.Errorf("a stopped reconnect = %v, %d connections", err, link2.count())
	}
}

// I1: a restore over a failed lease connection never resumes the capture just
// to stop it. The stop is asked on a fresh connection, under the scope leased
// again, and the scope is given back. A broker with no capture for the session
// any more has already restored, which is a restore done; a capture behind
// another gateway is not the session's, and is left alone. One whose broker is
// not there keeps the session.
func TestRestoreOverABrokenLease(t *testing.T) {
	a, link, r := upCounted(t)
	noSleep(t, nil)
	link.conn(0).stopErr = errors.New("eof")
	if err := a.RestoreTUN(); err != nil {
		t.Fatalf("restore over a broken lease: %v", err)
	}
	if got := link.conn(1).calls(); got != "session,gateway,acquire,stop,release,close" {
		t.Errorf("restore on a fresh connection = %s", got)
	}
	select {
	case <-r.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the session outlived its restore")
	}

	for name, gw := range map[string]privileged.TUNInfo{
		"already off":     {Phase: privileged.PhaseOff},
		"another session": {Gateway: privileged.Upstream{Port: 41000, User: testGateway.User, Pass: testGateway.Pass}, Phase: privileged.PhaseActive},
	} {
		t.Run(name, func(t *testing.T) {
			a, link, r := upCounted(t)
			link.conn(0).stopErr = errors.New("eof")
			link.set(nil, func(c *recordingConn) { c.gw = gw })
			if err := a.RestoreTUN(); err != nil {
				t.Fatalf("restore = %v", err)
			}
			if got := link.conn(1).calls(); got != "session,gateway,close" {
				t.Errorf("the restore touched a capture that is not the session's: %s", got)
			}
			select {
			case <-r.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("the session outlived its restore")
			}
		})
	}

	a2, link2, r2 := upCounted(t)
	link2.conn(0).stopErr = errors.New("eof")
	link2.set(errors.New("no socket"), nil)
	if err := a2.RestoreTUN(); !errors.Is(err, ErrTUNUnavailable) {
		t.Errorf("restore with no broker = %v", err)
	}
	if _, tl := a2.tunSession(); tl == nil || r2.tun == nil {
		t.Error("a restore that never reached the broker let the session go")
	}
	// A broker whose read fails, or that will not lease the scope again, keeps
	// the session too.
	link2.set(nil, func(c *recordingConn) { c.gwErr = errors.New("eof") })
	if err := a2.RestoreTUN(); !errors.Is(err, ErrTUNUnavailable) {
		t.Errorf("restore whose read fails = %v", err)
	}
	link2.set(nil, func(c *recordingConn) { c.acquireErr = errors.New("eof") })
	if err := a2.RestoreTUN(); !errors.Is(err, ErrTUNUnavailable) {
		t.Errorf("restore that cannot lease = %v", err)
	}
	link2.set(nil, func(c *recordingConn) { c.acquireErr = &privileged.Error{Code: privileged.CodeScopeHeld} })
	if err := a2.RestoreTUN(); err == nil || errors.Is(err, ErrTUNUnavailable) {
		t.Errorf("restore refused a lease = %v", err)
	}
	if _, tl := a2.tunSession(); tl == nil {
		t.Error("a failed restore let the session go")
	}
}

// A restore that lands after a reconnect moved the lease is asked on the
// connection the lease is on now.
func TestRestoreAfterTheLeaseMoved(t *testing.T) {
	a, link, r := upCounted(t)
	moved := &recordingConn{}
	_, tl := a.tunSession()
	stale := tl.connNow()
	if !a.swapLease(r, tl, moved, privileged.TUNInfo{}, false) {
		t.Fatal("swap refused")
	}
	if err := a.stopFresh(r.ID, tl, stale); err != nil || moved.calls() != "stop" || link.count() != 1 {
		t.Errorf("stop after a move = %v, %s", err, moved.calls())
	}
}

// With no session in this process the watch is the broker's, on a connection
// of its own: recovering takes nothing back, since there is nothing here to
// take back.
func TestWatchWithoutASessionTakesNothingBack(t *testing.T) {
	a := testApp(t)
	link := &countingLink{make: func() *recordingConn {
		return &recordingConn{watch: privileged.TUNInfo{Phase: privileged.PhaseRecovering, Gen: 3}}
	}}
	a.Broker = link
	if info, err := a.WatchTUN(0, time.Second); err != nil || info.Phase != privileged.PhaseRecovering {
		t.Errorf("recovering with no session = %+v, %v", info, err)
	}
	if link.count() != 1 || link.conn(0).calls() != "watch" {
		t.Errorf("a watch with no session did more: %d connections", link.count())
	}
	a.dropWatch()
	a.dropWatch() // nothing held: a no-op
	if !strings.HasSuffix(link.conn(0).calls(), "close") {
		t.Errorf("the watch connection was kept: %s", link.conn(0).calls())
	}
}
