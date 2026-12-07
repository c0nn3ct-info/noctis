package main

import (
	"errors"
	"runtime"
	"sync"
	"time"

	"noctis/internal/compile"
	"noctis/internal/privileged"
)

// The watch (design §4, "noctis-host"). Each core session the extension starts
// follows the machine's capture for as long as it runs: while the broker holds
// mode 3 the core dials through its gateway, a new capture generation brings a
// new gateway and a restart, and a capture that comes down puts the core back
// the way it always ran. A machine with no broker, or a broker with no
// capture, is today's helper exactly.
//
// The watch has a broker connection of its own. A watch holds its connection
// for the whole wait, and it holds no lease: the helper only ever reads the
// capture, so nothing it does can be mistaken for an owner's request.

// tunConn is what the watch needs of a broker connection. privileged.Conn is
// one; the tests use a fake.
type tunConn interface {
	TUNGateway() (privileged.TUNInfo, error)
	WatchTUN(sinceGen uint64, wait time.Duration) (privileged.TUNInfo, error)
	Close() error
}

// dialTUN reaches the machine's broker. A seam: the tests never touch the real
// endpoint.
var dialTUN = func() (tunConn, error) {
	return asTUNConn(privileged.Dial(privileged.DefaultEndpoint(runtime.GOOS)))
}

// asTUNConn keeps the typed nil a failed Dial returns out of the interface,
// where it would read as a connection.
func asTUNConn(c *privileged.Conn, err error) (tunConn, error) {
	if err != nil {
		return nil, err
	}
	return c, nil
}

// How long one watch waits for the capture to change, under the broker's
// MaxWatch so it re-asks before the broker cuts it short.
const tunWatchWait = 25 * time.Second

// tunRetry is the pause after anything goes wrong on the broker connection,
// and tunFirstWait how long a start waits for the watch's first answer before
// it runs the core as it always has. Vars so the tests can shorten them.
var (
	tunRetry     = 5 * time.Second
	tunFirstWait = 2 * time.Second
)

// tunMode is what the capture means for the browser core.
type tunMode int

const (
	// tunDirect: no capture. The core runs as it always has, bound to the
	// adapter the extension's preference names.
	tunDirect tunMode = iota
	// tunThrough: the capture is active. Everything the core dials goes
	// through the broker's gateway.
	tunThrough
	// tunHeld: the capture holds the machine fail-closed -- blocked, being
	// prepared or recovered, or a teardown that failed. Nothing can leave, the
	// gateway included, so the core stays stopped. It does not fall back to
	// dialling out by itself: the filter is still there, and the browser is
	// meant to fail closed with everything else.
	tunHeld
)

// tunState is the capture as the browser core follows it.
type tunState struct {
	mode tunMode
	gen  uint64
	gw   compile.Gateway
}

// sameCore reports whether a core built for a still serves b: the same mode,
// and in mode 3 the same capture generation and gateway.
func (a tunState) sameCore(b tunState) bool {
	if a.mode != b.mode {
		return false
	}
	return a.mode != tunThrough || (a.gen == b.gen && a.gw == b.gw)
}

// tunStateOf reads one broker answer, and reports false for one that says
// nothing about the capture: a connection that failed, a broker that refused.
func tunStateOf(info privileged.TUNInfo, err error) (tunState, bool) {
	if err != nil {
		var perr *privileged.Error
		if !errors.As(err, &perr) {
			return tunState{}, false
		}
		switch perr.Code {
		case privileged.CodeNoTUN, privileged.CodeUnsupported:
			return tunState{mode: tunDirect}, true
		case privileged.CodeRestoreFailed:
			return tunState{mode: tunHeld}, true
		}
		return tunState{}, false
	}
	switch info.Phase {
	case "", privileged.PhaseOff:
		return tunState{mode: tunDirect, gen: info.Gen}, true
	case privileged.PhaseActive:
		// An active capture that names no usable gateway leaves the browser
		// nothing it could dial: the filter is up either way.
		if info.Gateway.Validate() != nil {
			return tunState{mode: tunHeld, gen: info.Gen}, true
		}
		gw := compile.Gateway{Port: info.Gateway.Port, User: info.Gateway.User, Pass: info.Gateway.Pass}
		return tunState{mode: tunThrough, gen: info.Gen, gw: gw}, true
	}
	return tunState{mode: tunHeld, gen: info.Gen}, true
}

// tunFollower is one core session's watch. It reports every change of the
// capture to onChange, from its own goroutine, until it is stopped.
type tunFollower struct {
	dial     func() (tunConn, error)
	onChange func(tunState)
	retry    time.Duration // tunRetry, read once: the goroutine outlives stop
	quit     chan struct{}
	ready    chan struct{} // closed once the first state is known

	mu      sync.Mutex
	conn    tunConn
	stopped bool
	latest  tunState
	known   bool
}

// newTUNFollower makes a watch that has not started yet, so whoever starts it
// can hand onChange the watch itself.
func newTUNFollower(dial func() (tunConn, error)) *tunFollower {
	return &tunFollower{dial: dial, retry: tunRetry, quit: make(chan struct{}), ready: make(chan struct{})}
}

// start runs the watch. onChange is told the first state and every change
// after it.
func (f *tunFollower) start(onChange func(tunState)) {
	f.onChange = onChange
	go f.run()
}

// first waits up to wait for the watch's first answer. A watch that has none
// by then -- a broker slow to answer -- reads as no capture: the core starts as
// it always has, and the watch restarts it if the answer says otherwise.
func (f *tunFollower) first(wait time.Duration) tunState {
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-f.ready:
	case <-t.C:
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.latest
}

// stop ends the watch. The connection is closed under it, which is what wakes
// a watch blocked in its wait; stop does not wait for the goroutine, which may
// itself be waiting for the supervisor that is stopping it.
func (f *tunFollower) stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		return
	}
	f.stopped = true
	close(f.quit)
	if f.conn != nil {
		_ = f.conn.Close()
		f.conn = nil
	}
}

// report records a state and tells onChange when it differs from the last.
func (f *tunFollower) report(st tunState) {
	f.mu.Lock()
	changed := !f.known || !f.latest.sameCore(st)
	f.latest = st
	if !f.known {
		f.known = true
		close(f.ready)
	}
	f.mu.Unlock()
	if changed {
		f.onChange(st)
	}
}

// pause waits out the retry interval, and reports false once the watch is
// stopped.
func (f *tunFollower) pause() bool {
	t := time.NewTimer(f.retry)
	defer t.Stop()
	select {
	case <-f.quit:
		return false
	case <-t.C:
		return true
	}
}

// connect dials the broker for this watch, and keeps the connection where
// stop can close it.
func (f *tunFollower) connect() (tunConn, error) {
	c, err := f.dial()
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		_ = c.Close()
		return nil, errors.New("the watch is stopped")
	}
	f.conn = c
	return c, nil
}

// drop closes a connection that has failed.
func (f *tunFollower) drop(c tunConn) {
	f.mu.Lock()
	if f.conn == c {
		f.conn = nil
	}
	f.mu.Unlock()
	_ = c.Close()
}

func (f *tunFollower) run() {
	for {
		c, err := f.connect()
		if err != nil {
			// No broker, or none this helper trusts: the helper of today. Until
			// the first answer that is the state; after it, what was last
			// heard stands, so a broker that restarts under an active capture
			// does not send the browser out by itself.
			f.mu.Lock()
			known := f.known
			f.mu.Unlock()
			if !known {
				f.report(tunState{mode: tunDirect})
			}
			if !f.pause() {
				return
			}
			continue
		}
		if !f.follow(c) {
			return
		}
	}
}

// follow reads the capture over one connection until the connection fails,
// and reports false once the watch is stopped. The first read is the
// immediate one; every read after it waits for the generation to move.
func (f *tunFollower) follow(c tunConn) bool {
	info, err := c.TUNGateway()
	st, ok := tunStateOf(info, err)
	if !ok {
		f.drop(c)
		return f.pause()
	}
	f.report(st)
	since := info.Gen
	for {
		info, err := c.WatchTUN(since, tunWatchWait)
		st, ok := tunStateOf(info, err)
		if !ok {
			f.drop(c)
			return f.pause()
		}
		f.report(st)
		if err != nil {
			// A coded refusal comes back at once; asking again at once would
			// spin.
			if !f.pause() {
				return false
			}
			continue
		}
		since = info.Gen
	}
}
