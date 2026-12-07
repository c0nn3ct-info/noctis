package tun

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// guardRig is a rig whose filter reports are a channel the test sends on.
func guardRig(t *testing.T, check time.Duration, withReports bool) (*rig, chan struct{}) {
	t.Helper()
	ch := make(chan struct{}, 1)
	r := newRig(t, "", func(c *ManagerConfig) {
		if withReports {
			// Like the real watcher, the reported channel is closed once stop
			// is; ch itself stays open because tests send on it after Shutdown.
			c.FilterChanges = func(stop <-chan struct{}) <-chan struct{} {
				out := make(chan struct{}, 1)
				go func() {
					defer close(out)
					for {
						select {
						case <-stop:
							return
						case v := <-ch:
							select {
							case out <- v:
							case <-stop:
								return
							}
						}
					}
				}()
				return out
			}
		}
		c.FilterCheck = check
	})
	return r, ch
}

func (p *fakePF) loadCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loads
}

// vanish makes the filter as another program's flush would leave it.
func (p *fakePF) vanish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rules = ""
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestFilterGuardReloadsRemovedTable(t *testing.T) {
	r, ch := guardRig(t, 0, true)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	before := r.pf.loadCount()
	r.pf.vanish()
	ch <- struct{}{}
	waitFor(t, "a reload", func() bool { return r.pf.loadCount() == before+1 })
	waitFor(t, "the report", func() bool { return strings.Contains(r.reports(), "loaded again") })
	if p := r.m.State().Phase; p != privileged.PhaseActive {
		t.Fatalf("phase %s, want active", p)
	}
	if got := r.pf.loaded(); got == "" {
		t.Fatal("the table is still gone")
	}
}

func TestFilterGuardLeavesAGoodTableAlone(t *testing.T) {
	r, ch := guardRig(t, 0, true)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	before := r.pf.loadCount()
	ch <- struct{}{}
	time.Sleep(100 * time.Millisecond)
	if n := r.pf.loadCount(); n != before {
		t.Fatalf("loads %d, want %d", n, before)
	}
	if got := r.reports(); got != "" {
		t.Fatalf("reported %q", got)
	}
}

func TestFilterGuardIgnoresStoppedCapture(t *testing.T) {
	r, ch := guardRig(t, 0, true)
	n := len(r.ev.list())
	ch <- struct{}{}
	time.Sleep(100 * time.Millisecond)
	if got := r.ev.since(n); len(got) != 0 || r.pf.loadCount() != 0 {
		t.Fatalf("PF touched: %v", got)
	}
	if got := r.reports(); got != "" {
		t.Fatalf("reported %q", got)
	}
}

func TestFilterGuardPeriodicCheck(t *testing.T) {
	r, _ := guardRig(t, 10*time.Millisecond, false)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	before := r.pf.loadCount()
	r.pf.vanish()
	waitFor(t, "a reload", func() bool { return r.pf.loadCount() > before })
}

func TestFilterGuardReloadFailureIsReported(t *testing.T) {
	r, ch := guardRig(t, 0, true)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	r.pf.vanish()
	r.pf.set("load", errors.New("nft is gone"))
	ch <- struct{}{}
	waitFor(t, "the report", func() bool { return strings.Contains(r.reports(), "could not be loaded again") })
}

func TestShutdownStopsTheGuard(t *testing.T) {
	r, ch := guardRig(t, 0, true)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	if err := r.m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	before := r.pf.loadCount()
	r.pf.vanish()
	ch <- struct{}{}
	time.Sleep(100 * time.Millisecond)
	if n := r.pf.loadCount(); n != before {
		t.Fatalf("loads %d, want %d", n, before)
	}
	if got := r.reports(); got != "" {
		t.Fatalf("reported %q", got)
	}
}

func TestFilterGuardReportsAStuckFailureOnce(t *testing.T) {
	r, _ := guardRig(t, 10*time.Millisecond, false)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	r.pf.vanish()
	r.pf.set("load", errors.New("nft is gone"))
	time.Sleep(100 * time.Millisecond)
	if n := strings.Count(r.reports(), "could not be loaded again"); n != 1 {
		t.Fatalf("%d failure reports, want 1:\n%s", n, r.reports())
	}
	r.pf.set("load", nil)
	waitFor(t, "the reload report", func() bool { return strings.Count(r.reports(), "has been loaded again") == 1 })
	r.pf.vanish()
	r.pf.set("load", errors.New("nft is gone"))
	waitFor(t, "a new failure report", func() bool { return strings.Count(r.reports(), "could not be loaded again") == 2 })
}

func setGuardStopWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := guardStopWait
	guardStopWait = d
	t.Cleanup(func() { guardStopWait = old })
}

func TestShutdownWaitsForTheWatcher(t *testing.T) {
	var killed atomic.Bool
	r := newRig(t, "", func(c *ManagerConfig) {
		c.FilterChanges = func(stop <-chan struct{}) <-chan struct{} {
			out := make(chan struct{}, 1)
			go func() {
				<-stop
				time.Sleep(100 * time.Millisecond)
				killed.Store(true)
				close(out)
			}()
			return out
		}
	})
	r.start()
	r.waitPhase(privileged.PhaseActive)
	if err := r.m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if !killed.Load() {
		t.Fatal("Shutdown returned before the watcher stopped")
	}
}

func TestShutdownDoesNotHangOnAStuckWatcher(t *testing.T) {
	setGuardStopWait(t, 50*time.Millisecond)
	r := newRig(t, "", func(c *ManagerConfig) {
		c.FilterChanges = func(<-chan struct{}) <-chan struct{} { return make(chan struct{}) }
	})
	r.start()
	r.waitPhase(privileged.PhaseActive)
	begin := time.Now()
	if err := r.m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(begin); d > 200*time.Millisecond {
		t.Fatalf("Shutdown took %s", d)
	}
}

// keepRig is a rig whose KeepTracking writes into the event trace.
func keepRig(t *testing.T, fail error) *rig {
	t.Helper()
	var ev *events
	r := newRig(t, "", func(c *ManagerConfig) {
		c.KeepTracking = func() error {
			ev.add("keep-tracking")
			return fail
		}
	})
	ev = r.ev
	return r
}

func indexOf(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

func TestStartKeepsTrackingBeforeTheFilter(t *testing.T) {
	r := keepRig(t, nil)
	r.start()
	l := r.ev.list()
	k, load := indexOf(l, "keep-tracking"), indexOf(l, "pf.load:none")
	if k < 0 || load < 0 || k > load {
		t.Fatalf("keep-tracking at %d, first load at %d: %v", k, load, l)
	}
}

func TestGuardRestoresTrackingWithTheFilter(t *testing.T) {
	r := keepRig(t, nil)
	r.m.cfg.FilterCheck = 0
	r.start()
	r.waitPhase(privileged.PhaseActive)
	n := len(r.ev.list())
	r.pf.vanish()
	r.m.checkFilter()
	got := r.ev.since(n)
	if len(got) != 2 || got[0] != "keep-tracking" || !strings.HasPrefix(got[1], "pf.load:") {
		t.Fatalf("events after the flush: %v", got)
	}
}

func TestKeepTrackingErrorIsOnlyReported(t *testing.T) {
	r := keepRig(t, errors.New("nft is busy"))
	r.start()
	r.waitPhase(privileged.PhaseActive)
	if !strings.Contains(r.reports(), "nft is busy") {
		t.Fatalf("reports %q", r.reports())
	}
}

func TestGuardSwitchesPFBackOn(t *testing.T) {
	r, _ := guardRig(t, 0, false)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	n := len(r.ev.list())
	r.pf.off = true
	r.pf.token = "5678"
	r.m.checkFilter()
	got := strings.Join(r.ev.since(n), " ")
	if !strings.Contains(got, "pf.enable") || !strings.Contains(got, "pf.release:1234") || strings.Contains(got, "pf.load:") {
		t.Fatalf("events %q", got)
	}
	if rec := r.record(); rec == nil || rec.PFToken != "5678" {
		t.Fatalf("record %+v", rec)
	}
	if !strings.Contains(r.reports(), "switched off by another program and has been switched on again") {
		t.Fatalf("reports %q", r.reports())
	}
}

func TestGuardDoesNothingWhenPFStatusIsUnreadable(t *testing.T) {
	r, _ := guardRig(t, 0, false)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	n := len(r.ev.list())
	r.pf.set("enabled", errors.New("weird"))
	r.m.checkFilter()
	r.m.checkFilter()
	got := strings.Join(r.ev.since(n), " ")
	if strings.Contains(got, "pf.enable") || strings.Contains(got, "pf.load:") {
		t.Fatalf("events %q", got)
	}
	if c := strings.Count(r.reports(), "could not read whether the packet filter is on"); c != 1 {
		t.Fatalf("reported %d times: %q", c, r.reports())
	}
}

func TestGuardRepairsBothAtOnce(t *testing.T) {
	r, _ := guardRig(t, 0, false)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	n := len(r.ev.list())
	r.pf.off = true
	r.pf.vanish()
	r.m.checkFilter()
	rep := r.reports()
	if !strings.Contains(rep, "has been switched on again") || !strings.Contains(rep, "has been loaded again") {
		t.Fatalf("reports %q", rep)
	}
	ev := r.ev.since(n)
	en, ld := -1, -1
	for i, e := range ev {
		if e == "pf.enable" && en < 0 {
			en = i
		}
		if strings.HasPrefix(e, "pf.load:") && ld < 0 {
			ld = i
		}
	}
	if en < 0 || ld < 0 || en > ld {
		t.Fatalf("order: %v", ev)
	}
}

// On Windows the wanted filter set follows the machine's interfaces (an
// internal Hyper-V switch is let through): a switch that comes or goes changes
// what Render gives while the engine still holds exactly what was loaded. That
// is an update, not another program's doing, and is said as one.
func TestFilterGuardUpdatesAChangedSetWithoutBlamingAnotherProgram(t *testing.T) {
	r, ch := guardRig(t, 0, true)
	r.pf.exact, r.pf.note = true, "interfaces v1"
	r.start()
	r.waitPhase(privileged.PhaseActive)
	before := r.pf.loadCount()
	r.pf.renote("interfaces v2")
	ch <- struct{}{}
	waitFor(t, "a reload", func() bool { return r.pf.loadCount() == before+1 })
	waitFor(t, "the report", func() bool { return strings.Contains(r.reports(), "network interfaces changed") })
	if got := r.reports(); strings.Contains(got, "another program") {
		t.Fatalf("an interface change was blamed on another program: %q", got)
	}
	if got := r.pf.loaded(); !strings.Contains(got, "interfaces v2") {
		t.Fatalf("loaded %q, want the new set", got)
	}
	// The set now in place is the reference: a check that finds it is quiet.
	n := len(r.reports())
	ch <- struct{}{}
	time.Sleep(50 * time.Millisecond)
	if r.pf.loadCount() != before+1 || len(r.reports()) != n {
		t.Fatalf("a good table was touched: loads %d, reports %q", r.pf.loadCount(), r.reports())
	}
}

// A changed set over a filter that is gone is still a removal.
func TestFilterGuardChangedSetAndRemovedTable(t *testing.T) {
	r, ch := guardRig(t, 0, true)
	r.pf.exact, r.pf.note = true, "interfaces v1"
	r.start()
	r.waitPhase(privileged.PhaseActive)
	r.pf.renote("interfaces v2")
	r.pf.vanish()
	ch <- struct{}{}
	waitFor(t, "the report", func() bool { return strings.Contains(r.reports(), "removed by another program") })
	if strings.Contains(r.reports(), "network interfaces changed") {
		t.Fatalf("reports %q", r.reports())
	}
}

// A changed set the engine refuses says so, under the same cause.
func TestFilterGuardChangedSetFailsToLoad(t *testing.T) {
	r, ch := guardRig(t, 0, true)
	r.pf.exact, r.pf.note = true, "interfaces v1"
	r.start()
	r.waitPhase(privileged.PhaseActive)
	r.pf.renote("interfaces v2")
	r.pf.set("load", errors.New("engine says no"))
	ch <- struct{}{}
	waitFor(t, "the report", func() bool {
		got := r.reports()
		return strings.Contains(got, "network interfaces changed") && strings.Contains(got, "engine says no")
	})
}

// When the capture dies the wanted set loses the capture interface; the engine
// still holds the set loaded for it. That move is the Manager's own, not the
// machine's interfaces changing, so the guard updates the set without a report
// (measured on Windows: "the network interfaces changed" after a killed core).
func TestFilterGuardUpdatesQuietlyWhenTheCaptureGoesDown(t *testing.T) {
	r, ch := guardRig(t, 0, true)
	r.pf.exact = true
	r.start()
	r.waitPhase(privileged.PhaseActive)
	r.cap(0).die(errors.New("exit status 2"))
	r.waitPhase(privileged.PhaseBlocked)
	n := len(r.reports())
	ch <- struct{}{}
	time.Sleep(100 * time.Millisecond)
	if got := r.reports()[n:]; strings.Contains(got, "network interfaces changed") || strings.Contains(got, "another program") {
		t.Fatalf("the capture going down was reported as a change: %q", got)
	}
	if got := r.pf.loaded(); strings.Contains(got, r.record().Interface) && r.record().Interface != "" {
		t.Fatalf("the set still lets the dead capture's interface through: %q", got)
	}
}
