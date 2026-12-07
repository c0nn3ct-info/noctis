package tun

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setWFPAlive(t *testing.T, d time.Duration) {
	t.Helper()
	old := wfpAliveEvery
	wfpAliveEvery = d
	t.Cleanup(func() { wfpAliveEvery = old })
}

func setWFPQuiet(t *testing.T, quiet, max time.Duration) {
	t.Helper()
	oq, om := wfpQuiet, wfpQuietMax
	wfpQuiet, wfpQuietMax = quiet, max
	t.Cleanup(func() { wfpQuiet, wfpQuietMax = oq, om })
}

// fakeSub is a WFPSubscribe whose notify the test calls, as the engine would.
type fakeSub struct {
	mu      sync.Mutex
	notify  func()
	subs    int
	ends    int
	fail    error // returned by subscribe
	dead    atomic.Bool
	started chan struct{}
}

func newFakeSub() *fakeSub { return &fakeSub{started: make(chan struct{}, 8)} }

func (f *fakeSub) subscribe(notify func()) (func() error, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		f.subs++
		return nil, nil, f.fail
	}
	f.subs++
	f.notify = notify
	f.dead.Store(false)
	f.started <- struct{}{}
	alive := func() error {
		if f.dead.Load() {
			return errors.New("engine gone")
		}
		return nil
	}
	end := func() {
		f.mu.Lock()
		f.ends++
		f.mu.Unlock()
	}
	return alive, end, nil
}

func (f *fakeSub) fire() {
	f.mu.Lock()
	n := f.notify
	f.mu.Unlock()
	n()
}

func waitStarted(t *testing.T, f *fakeSub) {
	t.Helper()
	select {
	case <-f.started:
	case <-time.After(2 * time.Second):
		t.Fatal("never subscribed")
	}
}

func noReport(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
		t.Fatal("an extra report")
	case <-time.After(50 * time.Millisecond):
	}
}

// A burst of notifications, as one Load of dozens of filters makes, is one
// report; the engine's callback never blocks on a full channel.
func TestWFPWatcherCoalescesABurst(t *testing.T) {
	setWatchRestart(t, time.Hour)
	setWFPAlive(t, time.Hour)
	setWFPQuiet(t, 10*time.Millisecond, time.Second)
	f := newFakeSub()
	stop := make(chan struct{})
	defer close(stop)
	ch := NewWFPWatcher(f.subscribe)(stop)
	waitStarted(t, f)
	noReport(t, ch) // the first subscription reports nothing by itself
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			f.fire()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the callback blocked")
	}
	<-ch
	noReport(t, ch)
	f.fire()
	<-ch
}

// A program that deletes filters one by one is reported once it pauses, not
// on its first deletion; one that never pauses is still reported within
// wfpQuietMax.
func TestWFPWatcherWaitsForAPause(t *testing.T) {
	setWatchRestart(t, time.Hour)
	setWFPAlive(t, time.Hour)
	setWFPQuiet(t, 40*time.Millisecond, 150*time.Millisecond)
	f := newFakeSub()
	stop := make(chan struct{})
	defer close(stop)
	ch := NewWFPWatcher(f.subscribe)(stop)
	waitStarted(t, f)
	// Deletions 5 ms apart for 100 ms: no report while they go on.
	t0 := time.Now()
	for time.Since(t0) < 100*time.Millisecond {
		f.fire()
		time.Sleep(5 * time.Millisecond)
		select {
		case <-ch:
			t.Fatalf("reported %v into the burst", time.Since(t0))
		default:
		}
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("no report after the pause")
	}
	// Endless churn: reported by the limit.
	t0 = time.Now()
	for {
		f.fire()
		time.Sleep(5 * time.Millisecond)
		select {
		case <-ch:
			if d := time.Since(t0); d < 100*time.Millisecond || d > 600*time.Millisecond {
				t.Fatalf("reported after %v, want about 150ms", d)
			}
			return
		default:
		}
		if time.Since(t0) > 2*time.Second {
			t.Fatal("churn never reported")
		}
	}
}

// Stop ends the subscription before the channel closes, and a callback that
// comes late (the engine's thread racing the stop) neither panics nor reports.
func TestWFPWatcherStopEndsTheSubscription(t *testing.T) {
	setWatchRestart(t, time.Hour)
	setWFPAlive(t, time.Hour)
	f := newFakeSub()
	stop := make(chan struct{})
	ch := NewWFPWatcher(f.subscribe)(stop)
	waitStarted(t, f)
	close(stop)
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("a report instead of the close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("not closed after stop")
	}
	f.mu.Lock()
	ends := f.ends
	f.mu.Unlock()
	if ends != 1 {
		t.Fatalf("%d ends, want 1", ends)
	}
	f.fire() // a late callback must neither panic nor block
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("a report after the close")
		}
	default:
	}
}

// A session the engine dropped is noticed by the liveness check; the watcher
// subscribes again and reports once, since changes made meanwhile were missed.
func TestWFPWatcherSubscribesAgainAfterTheEngineWentAway(t *testing.T) {
	setWFPQuiet(t, time.Millisecond, 10*time.Millisecond)
	setWatchRestart(t, 10*time.Millisecond)
	setWFPAlive(t, 10*time.Millisecond)
	f := newFakeSub()
	stop := make(chan struct{})
	defer close(stop)
	ch := NewWFPWatcher(f.subscribe)(stop)
	waitStarted(t, f)
	f.dead.Store(true)
	waitStarted(t, f)
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("no report after subscribing again")
	}
	f.mu.Lock()
	subs, ends := f.subs, f.ends
	f.mu.Unlock()
	if subs != 2 || ends != 1 {
		t.Fatalf("subscriptions %d, ends %d", subs, ends)
	}
}

// A subscription the engine refuses (BFE not running yet) is tried again.
func TestWFPWatcherRetriesARefusedSubscription(t *testing.T) {
	setWFPQuiet(t, time.Millisecond, 10*time.Millisecond)
	setWatchRestart(t, 10*time.Millisecond)
	setWFPAlive(t, time.Hour)
	f := newFakeSub()
	f.fail = errors.New("engine not running")
	stop := make(chan struct{})
	defer close(stop)
	ch := NewWFPWatcher(f.subscribe)(stop)
	time.Sleep(50 * time.Millisecond)
	f.mu.Lock()
	f.fail = nil
	f.mu.Unlock()
	waitStarted(t, f)
	f.mu.Lock()
	subs := f.subs
	f.mu.Unlock()
	if subs < 2 {
		t.Fatalf("%d attempts", subs)
	}
	<-ch // the retry reports once
}
