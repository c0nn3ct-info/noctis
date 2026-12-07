package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"noctis/internal/privileged"
)

// The owner's side of a capture that has faulted (§5, "capture crash while
// active", "restore fails" and "broker crash, owner alive"). The broker keeps
// the machine fail-closed and never retries by itself: what happens next is the
// owner's choice, and these are the calls the interface makes to offer it. A
// retry raises the capture again under the same session; a restore takes it
// down and ends the session, so the machine has its own network back and
// nothing tunnels. A broker that restarted is taken back to the session by the
// session's own watcher (tunwatch.go), within the grace the broker gives it,
// whichever interface runs the session, or none.

// ErrNoTUNSession is a retry or restore asked of a process that runs no mode-3
// session. Only the owner of a capture can act on it.
var ErrNoTUNSession = errors.New("no mode-3 session is running in this process")

// errCaptureEnded is a broker that holds no capture for this session any more:
// its grace ran out, or it restored for an owner it thought had left. It is
// final: the reconnect path never raises a fresh capture, whose gateway would
// be one the session's core does not dial. A restore that meets it has nothing
// left to do.
var errCaptureEnded = errors.New("the capture has ended; traffic is no longer tunnelled")

// errNotResumable is a broker that holds a capture, but not one waiting for this
// session: in another phase, or behind another gateway. It is final too, and
// nothing is raised or taken down.
var errNotResumable = errors.New("the privileged component holds no capture waiting for this session")

// tunRedial is the wait before each attempt to take the session back to a
// broker that restarted: at once, then after one, two and four seconds. All of
// it fits well inside the broker's sixty-second grace (§5), so a broker that is
// coming back is caught, and one that is not is given up on while the grace
// still has time to put the machine back. tunSleep waits one out, and reports
// false if quit closed first; both are seams for a test.
var (
	tunRedial = []time.Duration{0, time.Second, 2 * time.Second, 4 * time.Second}
	tunSleep  = func(d time.Duration, quit <-chan struct{}) bool {
		if d <= 0 {
			return true
		}
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
			return true
		case <-quit:
			return false
		}
	}
)

// tunSession is this process's mode-3 session and its lease, or nils.
func (a *App) tunSession() (*Running, *tunLease) {
	a.tunMu.Lock()
	defer a.tunMu.Unlock()
	if a.tunRun == nil {
		return nil, nil
	}
	return a.tunRun, a.tunRun.tun
}

// takeTUN hands the session's lease to the caller, once: Stop releases what it
// takes, and a Restore or a reconnect racing it finds nothing left to act on.
// Every Running comes from Up, which sets its app.
func (r *Running) takeTUN() *tunLease {
	r.app.tunMu.Lock()
	defer r.app.tunMu.Unlock()
	t := r.tun
	r.tun = nil
	if r.app.tunRun == r {
		r.app.tunRun = nil
	}
	return t
}

// connNow is the lease's current connection.
func (t *tunLease) connNow() BrokerConn {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conn
}

// gatewayNow is the gateway the broker last named for the lease.
func (t *tunLease) gatewayNow() privileged.Upstream {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.info.Gateway
}

// TUNState reads the capture's phase, always on a connection of its own that it
// closes after: never on the lease's, since a read gives up on a broker that
// does not answer by putting a deadline on its connection, and a lease
// connection left unusable is one the broker reads as its owner leaving. No
// capture at all is the off phase rather than an error. The gateway's
// credentials are dropped before the answer is returned: no caller of this has
// a use for them, and a frame is no place for a secret.
func (a *App) TUNState() (privileged.TUNInfo, error) {
	conn, err := a.brokerLink().Dial()
	if err != nil {
		return privileged.TUNInfo{}, fmt.Errorf("%w: %s", ErrTUNUnavailable, err)
	}
	defer conn.Close()
	return tunView(conn.TUNGateway())
}

// WatchTUN waits up to wait for the capture's generation to pass sinceGen, and
// reads its state either way, credentials dropped as in TUNState.
//
// For this process's own mode-3 session the answer is its watcher's: the
// watcher holds the one watch on the broker and takes the session back after a
// broker restart, and an interface waiting here only waits for what the watcher
// has heard. Without a session in this process, the watch is the broker's, on
// a connection of its own kept between calls: a watch holds its connection for
// the whole wait, so it cannot share a lease's. A connection that fails is
// closed — after a timed-out watch its next frame may be anyone's — and the
// next call dials again.
func (a *App) WatchTUN(sinceGen uint64, wait time.Duration) (privileged.TUNInfo, error) {
	if _, t := a.tunSession(); t != nil && t.watch != nil {
		return t.watch.wait(sinceGen, wait), nil
	}
	a.watchMu.Lock()
	defer a.watchMu.Unlock()
	a.watchConnMu.Lock()
	conn := a.watchConn
	a.watchConnMu.Unlock()
	if conn == nil {
		var err error
		if conn, err = a.brokerLink().Dial(); err != nil {
			return privileged.TUNInfo{}, fmt.Errorf("%w: %s", ErrTUNUnavailable, err)
		}
		a.watchConnMu.Lock()
		a.watchConn = conn
		a.watchConnMu.Unlock()
	}
	info, err := tunView(conn.WatchTUN(sinceGen, wait))
	if err != nil {
		a.forgetWatch(conn)
	}
	return info, err
}

// forgetWatch closes a watch connection and stops holding it, unless a later
// one has already taken its place.
func (a *App) forgetWatch(conn BrokerConn) {
	_ = conn.Close()
	a.watchConnMu.Lock()
	if a.watchConn == conn {
		a.watchConn = nil
	}
	a.watchConnMu.Unlock()
}

// dropWatch closes the watch connection, waking a watch still waiting on it, so
// the next session's first watch dials afresh rather than queueing behind it.
func (a *App) dropWatch() {
	a.watchConnMu.Lock()
	conn := a.watchConn
	a.watchConn = nil
	a.watchConnMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// reconnectTUN takes this process's mode-3 session back to the broker after its
// lease's connection failed — stale is the connection that did. It dials again,
// and only when the broker says the capture is recovering behind the very
// gateway the session's core dials does it lease the scope again and ask
// tun.start with the same session id and the same spec, upstream included,
// which is what the broker's grace resume matches on (§5). Anything else is
// final and raises nothing: no capture is errCaptureEnded, any other is
// errNotResumable. A fresh capture would come with a gateway the core cannot
// reach, behind a filter that blocks everything else.
//
// A connection or broker that is not there yet is tried again on tunRedial,
// until quit closes; a refusal the broker gave is final. A resume the broker
// refused after the session had claimed the capture leaves it blocked under
// this session, so the connection becomes the lease's all the same: letting it
// go would be the owner leaving, and the broker would restore. A capture that
// comes back with another gateway is no resume, and is taken down again. A
// session that stopped while this ran gets nothing back.
func (a *App) reconnectTUN(stale BrokerConn, quit <-chan struct{}) error {
	a.reconnMu.Lock()
	defer a.reconnMu.Unlock()
	r, t := a.tunSession()
	if t == nil {
		return ErrNoTUNSession
	}
	if t.connNow() != stale {
		return nil // another call has already taken the session back
	}
	gateway := t.gatewayNow()
	var last error
	for _, wait := range tunRedial {
		if !tunSleep(wait, quit) {
			return ErrNoTUNSession
		}
		conn, info, err := a.resumeLease(r.ID, t.spec, gateway)
		if err == nil && info.Gateway != gateway {
			giveBack(conn)
			return fmt.Errorf("%w: the capture came back with another gateway; reconnect the session", ErrTUNUnavailable)
		}
		if conn != nil && !a.swapLease(r, t, conn, info, err == nil) {
			giveBack(conn)
			return ErrNoTUNSession
		}
		if err == nil {
			return nil
		}
		last = err
		if !transport(err) {
			break
		}
	}
	if errors.Is(last, errCaptureEnded) || errors.Is(last, errNotResumable) {
		return last
	}
	return fmt.Errorf("%w: the privileged component did not take the session back: %w", ErrTUNUnavailable, last)
}

// swapLease moves the session's lease onto conn, with the broker's answer when
// it gave one, and lets the old connection go. It reports false when the
// session stopped meanwhile, and then touches nothing.
func (a *App) swapLease(r *Running, t *tunLease, conn BrokerConn, info privileged.TUNInfo, answered bool) bool {
	a.tunMu.Lock()
	if r.tun != t {
		a.tunMu.Unlock()
		return false
	}
	t.mu.Lock()
	old := t.conn
	t.conn = conn
	if answered {
		t.info = info
	}
	t.mu.Unlock()
	a.tunMu.Unlock()
	_ = old.Close()
	return true
}

// resumeLease is one attempt at a session's lease on a fresh connection. It
// reads the capture before it asks for anything (F6): only a capture that is
// recovering behind gateway is this session's to resume. A non-nil connection
// with an error is a resume the broker refused once the lease was taken; see
// reconnectTUN.
func (a *App) resumeLease(session string, spec privileged.TUNSpec, gateway privileged.Upstream) (BrokerConn, privileged.TUNInfo, error) {
	conn, err := a.brokerLink().Dial()
	if err != nil {
		return nil, privileged.TUNInfo{}, err
	}
	conn.SetSession(session)
	if err := waitingFor(conn, gateway, privileged.PhaseRecovering); err != nil {
		_ = conn.Close()
		return nil, privileged.TUNInfo{}, err
	}
	if err := conn.AcquireScope(tunScope, privileged.ScopeSpec{Kind: "tun"}); err != nil {
		_ = conn.Close()
		return nil, privileged.TUNInfo{}, err
	}
	info, err := conn.StartTUN(tunScope, spec)
	if err != nil && transport(err) {
		_ = conn.ReleaseScope(tunScope)
		_ = conn.Close()
		return nil, privileged.TUNInfo{}, err
	}
	if err != nil {
		return conn, privileged.TUNInfo{}, tunErr(err)
	}
	return conn, info, nil
}

// waitingFor reads the capture on conn and refuses unless it is this
// session's — behind gateway — and, when phases are given, in one of them. No
// capture, or one in the off phase, is errCaptureEnded; another session's, or
// one in another phase, errNotResumable. A read that fails is passed on as it
// came, so a broker not back yet is tried again.
func waitingFor(conn BrokerConn, gateway privileged.Upstream, phases ...privileged.TUNPhase) error {
	st, err := conn.TUNGateway()
	var pe *privileged.Error
	switch {
	case errors.As(err, &pe) && pe.Code == privileged.CodeNoTUN:
		return errCaptureEnded
	case err != nil:
		return err
	case st.Phase == privileged.PhaseOff:
		return errCaptureEnded
	case st.Gateway != gateway:
		return fmt.Errorf("%w: it is another session's", errNotResumable)
	}
	for _, p := range phases {
		if st.Phase == p {
			return nil
		}
	}
	if len(phases) == 0 {
		return nil
	}
	return fmt.Errorf("%w: it is %s", errNotResumable, st.Phase)
}

// giveBack takes down a capture raised on conn and lets the connection go.
func giveBack(conn BrokerConn) {
	_ = conn.StopTUN(tunScope)
	_ = conn.ReleaseScope(tunScope)
	_ = conn.Close()
}

// transport reports whether err is the connection failing rather than the
// broker answering: an answer carries a code, or, from a broker in-process, is
// one of the privileged package's own sentinels. The reconnect's own verdicts
// are answers too.
func transport(err error) bool {
	var pe *privileged.Error
	return !errors.As(err, &pe) && !errors.Is(err, privileged.ErrRestoreFailed) && !errors.Is(err, privileged.ErrUnsupported) &&
		!errors.Is(err, errCaptureEnded) && !errors.Is(err, errNotResumable) && !errors.Is(err, ErrNoTUNSession)
}

// RetryTUN raises the capture again for this process's mode-3 session: tun.start
// once more, on the lease's connection and with the spec the session was raised
// with (the Task 9 ruling: a retry is a repeated start while blocked). The
// filter is never lifted while it runs. A refusal that left the filter up is
// told apart as privileged.ErrRestoreFailed. A lease connection that has failed
// is taken back to the broker instead, which resumes only a capture still
// waiting for the session.
func (a *App) RetryTUN() error {
	_, t := a.tunSession()
	if t == nil {
		return ErrNoTUNSession
	}
	conn := t.connNow()
	info, err := conn.StartTUN(t.scope, t.spec)
	if err != nil {
		if transport(err) {
			return a.reconnectTUN(conn, nil)
		}
		return tunErr(err)
	}
	t.mu.Lock()
	t.info = info
	t.mu.Unlock()
	t.watch.heard(info)
	return nil
}

// RestoreTUN takes the capture down and ends this process's mode-3 session: the
// machine gets its ordinary network back, and traffic leaves outside the tunnel
// from then on. A teardown the broker could not finish is
// privileged.ErrRestoreFailed, and then nothing is let go — the filter is
// still up, the session keeps its lease, and a retry, another restore or
// `noctis recover` can follow.
//
// A lease connection that has failed is not taken back first: a restore never
// resumes a capture only to stop it. The stop is asked on a fresh connection
// under the scope leased again (stopFresh), and a broker that holds no capture
// for the session any more has already restored: that is done, not a failure.
//
// While it runs the session's watcher is told the capture's end is this
// restore's, so it is never reported as one that ended under the session.
func (a *App) RestoreTUN() error {
	r, t := a.tunSession()
	if t == nil {
		return ErrNoTUNSession
	}
	t.watch.restoring(true)
	conn := t.connNow()
	err := conn.StopTUN(t.scope)
	if err != nil && transport(err) {
		err = a.stopFresh(r.ID, t, conn)
	}
	if errors.Is(err, errCaptureEnded) {
		err = nil
	}
	if err != nil {
		t.watch.restoring(false)
		return tunErr(err)
	}
	t.mu.Lock()
	t.stopped = true
	t.mu.Unlock()
	r.Stop(context.Background())
	return nil
}

// stopFresh asks for the session's capture to be taken down on a connection of
// its own, when the lease's has failed: dial, lease the scope again, tun.stop,
// give the scope back. The capture is read first, and one that is not the
// session's — another gateway — is left alone: the session's own is gone, so
// errCaptureEnded. A reconnect that moved the lease meanwhile is used instead.
func (a *App) stopFresh(session string, t *tunLease, stale BrokerConn) error {
	a.reconnMu.Lock()
	defer a.reconnMu.Unlock()
	if cur := t.connNow(); cur != stale {
		return cur.StopTUN(t.scope)
	}
	conn, err := a.brokerLink().Dial()
	if err != nil {
		return fmt.Errorf("%w: %s", ErrTUNUnavailable, err)
	}
	defer conn.Close()
	conn.SetSession(session)
	if err := waitingFor(conn, t.gatewayNow()); err != nil {
		if errors.Is(err, errNotResumable) {
			return errCaptureEnded
		}
		if transport(err) {
			return fmt.Errorf("%w: %s", ErrTUNUnavailable, err)
		}
		return err
	}
	if err := conn.AcquireScope(tunScope, privileged.ScopeSpec{Kind: "tun"}); err != nil {
		if transport(err) {
			return fmt.Errorf("%w: %s", ErrTUNUnavailable, err)
		}
		return err
	}
	err = conn.StopTUN(tunScope)
	_ = conn.ReleaseScope(tunScope)
	return err
}

// tunView is a broker's answer as the app hands it on: no capture is the off
// phase, and the gateway's credentials are zeroed.
func tunView(info privileged.TUNInfo, err error) (privileged.TUNInfo, error) {
	var pe *privileged.Error
	if errors.As(err, &pe) && pe.Code == privileged.CodeNoTUN {
		return privileged.TUNInfo{Phase: privileged.PhaseOff}, nil
	}
	if err != nil {
		return privileged.TUNInfo{}, err
	}
	info.Gateway = privileged.Upstream{}
	return info, nil
}

// tunErr names a refusal that kept the filter as privileged.ErrRestoreFailed,
// keeping the broker's own words. Over the wire it arrives as a coded
// *privileged.Error, which errors.Is cannot match; a broker in-process already
// returns the sentinel, and that and any other error are returned as they came.
func tunErr(err error) error {
	var pe *privileged.Error
	if errors.As(err, &pe) && pe.Code == privileged.CodeRestoreFailed {
		return fmt.Errorf("%w: %s", privileged.ErrRestoreFailed, pe.Message)
	}
	return err
}
