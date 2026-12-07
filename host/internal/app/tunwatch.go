package app

import (
	"errors"
	"sync"
	"time"

	"noctis/internal/privileged"
)

// The app owns a mode-3 session's lifecycle, not the interface that shows it
// (§5, "broker crash, owner alive": the client reconnects with the same session
// id). Every mode-3 Running gets a watcher from Up: it holds the one watch on
// the broker, takes the session back when the broker comes back recovering it,
// and keeps what it last heard. The TUI, the plain manager and the foreground
// commands all read the capture from it, so a session started by `noctis up
// --system 3` resumes after a broker restart exactly as one under the TUI does.

// Seams for a test. tunWatchOn starts a watcher for every mode-3 session;
// tunWatchWait is how long one watch waits on the broker; tunWatchBackoff is
// the pause after a watch that failed, so a broker that is down is not spun
// on; tunWatchPace is the least time between two watches that came back with
// nothing new, so a broker that answers at once is not spun on either.
var (
	tunWatchOn      = true
	tunWatchWait    = 25 * time.Second
	tunWatchBackoff = 5 * time.Second
	tunWatchPace    = time.Second
)

// errWatcherStopped is a watch asked for after its session ended.
var errWatcherStopped = errors.New("the session's watcher has stopped")

// TUNWatch is what this process's mode-3 session last heard of its capture.
type TUNWatch struct {
	// Info is the broker's last answer, with the gateway's credentials zeroed.
	Info privileged.TUNInfo
	// Err is why the last attempt to take the session back to the broker
	// failed; nil once one succeeds. Its text is the broker's or the OS's, so
	// whoever shows it passes it through present.Line.
	Err error
	// Ended is the capture gone under the session, not by its own restore:
	// traffic now leaves outside the tunnel, and the session's core still runs.
	Ended bool
}

// tunWatcher is one session's watcher. mu guards everything but the channels'
// identities, which are fixed at construction.
type tunWatcher struct {
	mu        sync.Mutex
	state     TUNWatch
	isRestore bool
	conn      BrokerConn // the watch's own connection; nil until dialled
	closed    bool
	wake      chan struct{} // closed and replaced on every change
	ended     chan struct{} // closed once, when the capture ends under the session
	quit      chan struct{} // closed by stop
	done      chan struct{} // closed when the loop has returned
}

func newTUNWatcher(info privileged.TUNInfo) *tunWatcher {
	info.Gateway = privileged.Upstream{}
	return &tunWatcher{
		state: TUNWatch{Info: info},
		wake:  make(chan struct{}), ended: make(chan struct{}),
		quit: make(chan struct{}), done: make(chan struct{}),
	}
}

// change applies f to the state under the lock and wakes every waiter.
func (w *tunWatcher) change(f func(*TUNWatch)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f(&w.state)
	close(w.wake)
	w.wake = make(chan struct{})
}

// heard records an answer from the broker. A generation older than the one
// already held is not taken: a retry's answer and the watch's can cross.
func (w *tunWatcher) heard(info privileged.TUNInfo) {
	if w == nil {
		return
	}
	info.Gateway = privileged.Upstream{}
	w.change(func(s *TUNWatch) {
		if info.Gen >= s.Info.Gen {
			s.Info = info
		}
	})
}

// failed records the last reconnect's outcome: nil clears it.
func (w *tunWatcher) failed(err error) { w.change(func(s *TUNWatch) { s.Err = err }) }

// end marks the capture ended under the session, once.
func (w *tunWatcher) end() {
	w.change(func(s *TUNWatch) {
		if !s.Ended {
			s.Ended = true
			close(w.ended)
		}
	})
}

// restoring marks a restore of the session's own in flight, or over without
// going through: an off phase meanwhile is the restore's, not an end.
func (w *tunWatcher) restoring(on bool) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.isRestore = on
	w.mu.Unlock()
}

func (w *tunWatcher) inRestore() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.isRestore
}

// current is the state and the channel that closes on its next change, read
// together so no change can fall between them.
func (w *tunWatcher) current() (TUNWatch, <-chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state, w.wake
}

func (w *tunWatcher) snapshot() TUNWatch {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state
}

// wait is a watch on what the watcher has heard: the state as soon as its
// generation passes since, or as it stands once wait has gone by or the state
// has changed some other way (a reconnect's error, say).
func (w *tunWatcher) wait(since uint64, wait time.Duration) privileged.TUNInfo {
	w.mu.Lock()
	info, wake := w.state.Info, w.wake
	w.mu.Unlock()
	if info.Gen > since {
		return info
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-wake:
	case <-t.C:
	case <-w.quit:
	}
	return w.snapshot().Info
}

// watchConn is the watcher's connection, dialled on first use.
func (w *tunWatcher) watchConn(link BrokerLink) (BrokerConn, error) {
	w.mu.Lock()
	c, closed := w.conn, w.closed
	w.mu.Unlock()
	if closed {
		return nil, errWatcherStopped
	}
	if c != nil {
		return c, nil
	}
	c, err := link.Dial()
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		_ = c.Close()
		return nil, errWatcherStopped
	}
	w.conn = c
	return c, nil
}

// forget closes a watch connection that failed, so the next watch dials again.
func (w *tunWatcher) forget(c BrokerConn) {
	_ = c.Close()
	w.mu.Lock()
	if w.conn == c {
		w.conn = nil
	}
	w.mu.Unlock()
}

// stop ends the watcher and waits for it: its connection is closed, which
// wakes a watch waiting on it, and every pause it takes ends with quit.
func (w *tunWatcher) stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	already := w.closed
	w.closed = true
	c := w.conn
	w.conn = nil
	w.mu.Unlock()
	if !already {
		close(w.quit)
	}
	if c != nil {
		_ = c.Close()
	}
	<-w.done
}

// pause waits d, and reports false if the watcher was stopped first.
func (w *tunWatcher) pause(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-w.quit:
		return false
	}
}

// startWatch gives a mode-3 session its watcher. Up calls it once the session
// owns its lease.
func (a *App) startWatch(r *Running, t *tunLease) {
	if !tunWatchOn {
		return
	}
	t.mu.Lock()
	w := newTUNWatcher(t.info)
	t.mu.Unlock()
	t.watch = w
	go a.watchLease(r, t, w)
}

// watchLease is the watcher's loop. Each answer is recorded. A recovering
// capture is a broker that restarted with this session's capture in its
// journal, and the session is taken back to it — unless a restore of its own
// is under way, which would only stop it again. An off capture is one that
// ended under the session, again unless its own restore ended it; either way
// there is nothing left to watch.
func (a *App) watchLease(r *Running, t *tunLease, w *tunWatcher) {
	defer close(w.done)
	since := w.snapshot().Info.Gen
	// resumed is the generation of the recovering answer a reconnect last took
	// the session back on: the broker has moved past it by then, and a late
	// answer still carrying it is not a reason to take the session back again.
	var resumed uint64
	for {
		conn, err := w.watchConn(a.brokerLink())
		if errors.Is(err, errWatcherStopped) {
			return
		}
		var info privileged.TUNInfo
		if err == nil {
			info, err = tunView(conn.WatchTUN(since, tunWatchWait))
			if err != nil {
				w.forget(conn)
			}
		}
		select {
		case <-w.quit:
			return
		default:
		}
		if err != nil {
			if !w.pause(tunWatchBackoff) {
				return
			}
			continue
		}
		fresh := info.Gen != since
		since = info.Gen
		w.heard(info)
		switch info.Phase {
		case privileged.PhaseRecovering:
			if w.inRestore() || info.Gen == resumed {
				break
			}
			rerr := a.reconnectTUN(t.connNow(), w.quit)
			if errors.Is(rerr, ErrNoTUNSession) {
				return
			}
			if rerr == nil {
				resumed = info.Gen
			}
			w.failed(rerr)
			if errors.Is(rerr, errCaptureEnded) {
				w.end()
				return
			}
		case privileged.PhaseOff:
			if !w.inRestore() {
				w.end()
			}
			return
		}
		if !fresh && !w.pause(tunWatchPace) {
			return
		}
	}
}

// TUNWatched is what this process's mode-3 session last heard of its capture,
// for an interface to show: false when there is no such session, or it runs
// without a watcher.
func (a *App) TUNWatched() (TUNWatch, bool) {
	_, t := a.tunSession()
	if t == nil || t.watch == nil {
		return TUNWatch{}, false
	}
	return t.watch.snapshot(), true
}

// TUNChanges is what the session's watcher last heard and a channel that
// closes on its next change, for a foreground command to follow the capture's
// phase. The channel is nil, which never closes, outside mode 3.
func (r *Running) TUNChanges() (TUNWatch, <-chan struct{}) {
	if r.app == nil {
		return TUNWatch{}, nil
	}
	r.app.tunMu.Lock()
	defer r.app.tunMu.Unlock()
	if r.tun == nil || r.tun.watch == nil {
		return TUNWatch{}, nil
	}
	return r.tun.watch.current()
}

// TUNEnded closes once the session's capture ends under it — not by its own
// restore — so a foreground command can say, once, that traffic is no longer
// tunnelled. Nil, which never closes, outside mode 3.
func (r *Running) TUNEnded() <-chan struct{} {
	if r.app == nil {
		return nil
	}
	r.app.tunMu.Lock()
	defer r.app.tunMu.Unlock()
	if r.tun == nil || r.tun.watch == nil {
		return nil
	}
	return r.tun.watch.ended
}
