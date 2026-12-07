package tun

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// journalAt writes a journal that stands at phase upTo, as a broker that died
// there would have left it, with the capture interface the record names.
func journalAt(t *testing.T, r *rig, upTo Step) {
	t.Helper()
	j, err := Open(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	sp := spec("proxy", "respect-rules")
	rec := Record{Session: sess, PFToken: "1234", Interface: "utun4", Gateway: gw, GatewayPort: 18081,
		Spec: sp, Upstream: sp.Upstream}
	for _, p := range []Step{Preparing, FilterUp, CaptureUp, Active, Blocked, Stopping, CaptureDown} {
		rec.Phase = p
		if err := j.Advance(rec); err != nil {
			// Blocked is not on the path to Stopping from every phase; a
			// phase the journal refuses is simply skipped.
			continue
		}
		if p == upTo {
			return
		}
	}
	t.Fatalf("no journal at %s", upTo)
}

// After a reboot the kernel holds no table: recovery loads the filter before
// it reports anything, with no capture interface in it.
func TestRecoverAfterRebootLoadsTheFilterFirst(t *testing.T) {
	r := newRig(t, "", nil)
	journalAt(t, r, Active)
	if r.pf.loaded() != "" {
		t.Fatal("the rig starts with a table")
	}
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "recover", r.ev.list(), []string{"pf.enable", "pf.load:none", "pf.hooked", "j:blocked"})
	want, err := RenderAnchor("", 4242, spec("proxy", "respect-rules").LANPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.pf.loaded(); got != want {
		t.Fatalf("loaded %q, want %q", got, want)
	}
	if p := r.m.State().Phase; p != privileged.PhaseRecovering {
		t.Fatalf("phase %s", p)
	}
}

func TestRecoverAfterRebootFailsWhenTheFilterCannotLoad(t *testing.T) {
	r := newRig(t, "", nil)
	journalAt(t, r, Active)
	r.pf.set("load", errors.New("nft is gone"))
	err := r.m.Recover(nil)
	if err == nil || !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "loading the filter") {
		t.Fatalf("err %v", err)
	}
	// The record stays for the caller's retry, and nothing is promised.
	if rec := r.record(); rec == nil || rec.Phase != Active {
		t.Fatalf("record %+v", rec)
	}
	if p := r.m.State().Phase; p != privileged.PhaseBlocked {
		t.Fatalf("phase %s", p)
	}
	if r.ev.has("j:blocked") || r.m.grace != nil {
		t.Fatalf("the grace began: %v", r.ev.list())
	}
	// The retry loads it.
	r.pf.set("load", nil)
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	if r.pf.loaded() == "" || r.m.State().Phase != privileged.PhaseRecovering {
		t.Fatalf("not recovered: %v", r.ev.list())
	}
}

// A teardown a reboot interrupted finds no table: it comes back before the
// teardown goes on, and the teardown flushes it as its last step.
func TestRecoverMidTeardownReloadsThenFinishes(t *testing.T) {
	r := newRig(t, "", nil)
	journalAt(t, r, CaptureDown)
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "recover", r.ev.list(), []string{"pf.enable", "pf.load:none", "pf.hooked", "pf.flush", "j:filter-down", "pf.release:1234", "j:done"})
	if r.record() != nil || r.m.State().Phase != privileged.PhaseOff {
		t.Fatal("not finished")
	}
}

func TestRecoverMidTeardownFailsWhenTheFilterCannotLoad(t *testing.T) {
	r := newRig(t, "", nil)
	journalAt(t, r, Stopping)
	r.pf.set("load", errors.New("nft is gone"))
	err := r.m.Recover(nil)
	if err == nil || !errors.Is(err, privileged.ErrRestoreFailed) {
		t.Fatalf("err %v", err)
	}
	if r.ev.has("pf.flush") || r.record() == nil {
		t.Fatalf("events %v", r.ev.list())
	}
}

// A filter a failed teardown kept is still held: another program removing the
// table is repaired, with no capture interface (none runs).
func TestGuardHoldsAKeptFilter(t *testing.T) {
	r := newRig(t, "", func(c *ManagerConfig) {
		c.CleanRoutes = func() error { return errors.New("rules stay") }
	})
	r.start()
	if err := r.m.Stop(scope); err == nil {
		t.Fatal("the stop succeeded")
	}
	if rec := r.record(); rec == nil || rec.Phase != Stopping {
		t.Fatalf("record %+v", rec)
	}
	before := r.pf.loadCount()
	r.pf.vanish()
	r.m.checkFilter()
	if n := r.pf.loadCount(); n != before+1 {
		t.Fatalf("loads %d, want %d", n, before+1)
	}
	if got := r.ev.list(); got[len(got)-1] != "pf.load:none" {
		t.Fatalf("events %v", got)
	}
	// Not reported as the broker's own failure with a second prefix.
	if strings.Contains(r.reports(), "mode 3") {
		t.Fatalf("reports %q", r.reports())
	}
}

func TestFilterHeldSpansEveryPhaseUpToFilterDown(t *testing.T) {
	for s, want := range map[Step]bool{
		Preparing: false, FilterUp: true, CaptureUp: true, Active: true, Blocked: true,
		Stopping: true, CaptureDown: true, FilterDown: false, Done: false,
	} {
		if got := filterHeld(s); got != want {
			t.Errorf("filterHeld(%s) = %v, want %v", s, got, want)
		}
	}
}

// The broker's reporter puts "mode 3:" in front of what it prints; the guard's
// own text must not carry it too.
func TestGuardReportsCarryNoModePrefix(t *testing.T) {
	r := newRig(t, "", nil)
	r.start()
	r.pf.vanish()
	r.m.checkFilter()
	if got := r.reports(); !strings.Contains(got, "loaded again") || strings.Contains(got, "mode 3") {
		t.Fatalf("reports %q", got)
	}
	r.pf.vanish()
	r.pf.set("load", errors.New("nft is gone"))
	r.m.checkFilter()
	if got := r.reports(); !strings.Contains(got, "could not be loaded again") || strings.Contains(got, "mode 3") {
		t.Fatalf("reports %q", got)
	}
}

// A core that was killed leaves its routing rules; the retry removes them
// before the new core starts.
func TestResumeCleansRoutesBeforeTheNewCore(t *testing.T) {
	var r *rig
	r = newRig(t, "", func(c *ManagerConfig) {
		c.CleanRoutes = func() error { r.ev.add("routes.clean"); return nil }
	})
	r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	n := len(r.ev.list())
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatal(err)
	}
	ev := r.ev.list()
	if clean, start := index(t, ev, "routes.clean", n), index(t, ev, "capture.start", n); clean > start {
		t.Fatalf("events %v", ev[n:])
	}
}

func TestResumeFailsWhenTheRoutesStay(t *testing.T) {
	stay := true
	r := newRig(t, "", func(c *ManagerConfig) {
		c.CleanRoutes = func() error {
			if stay {
				return errors.New("rules stay")
			}
			return nil
		}
	})
	r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	n := len(r.ev.list())
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil || !strings.Contains(err.Error(), "routing rules") {
		t.Fatalf("err %v", err)
	}
	if got := r.ev.since(n); len(got) != 0 {
		t.Fatalf("something ran: %v", got)
	}
	if p := r.m.State().Phase; p != privileged.PhaseBlocked {
		t.Fatalf("phase %s", p)
	}
	stay = false
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatal(err)
	}
}

// Recover can run long after the broker started (a retry), when a flush has
// removed the keeper along with the table, so the reload puts it back first.
func TestRecoveryReloadKeepsTracking(t *testing.T) {
	var r *rig
	r = newRig(t, "", func(c *ManagerConfig) {
		c.KeepTracking = func() error { r.ev.add("keep-tracking"); return nil }
	})
	journalAt(t, r, Active)
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "recover", r.ev.list(), []string{"keep-tracking", "pf.enable", "pf.load:none", "pf.hooked", "j:blocked"})
}

func TestResumeKeepsTrackingBeforeTheFilter(t *testing.T) {
	var r *rig
	r = newRig(t, "", func(c *ManagerConfig) {
		c.KeepTracking = func() error { r.ev.add("keep-tracking"); return nil }
	})
	r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	n := len(r.ev.list())
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatal(err)
	}
	ev := r.ev.list()
	if k, l := index(t, ev, "keep-tracking", n), index(t, ev, "pf.load:utun5", n); k > l {
		t.Fatalf("events %v", ev[n:])
	}
}

func TestRecoverReportsTheHold(t *testing.T) {
	_, r := crashed(t, nil) // the rig's grace is time.Hour
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.reports(), "holds the network for 1h0m0s") {
		t.Fatalf("report %q", r.reports())
	}
}

func TestGraceEndReportsTheNetworkBack(t *testing.T) {
	_, r := crashed(t, func(c *ManagerConfig) { c.Grace = 10 * time.Millisecond })
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	r.waitPhase(privileged.PhaseOff)
	// The report can land just after the phase is published.
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(r.reports(), "the network is given back") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(r.reports(), "the network is given back") {
		t.Fatalf("report %q", r.reports())
	}
}

func TestGraceEndFailureDoesNotReportTheNetworkBack(t *testing.T) {
	_, r := crashed(t, func(c *ManagerConfig) { c.Grace = 10 * time.Millisecond })
	r.pf.set("flush", errors.New("pf wedged"))
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	r.waitPhase(privileged.PhaseBlocked)
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(r.reports(), "pf wedged") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(r.reports(), "pf wedged") {
		t.Fatalf("report %q", r.reports())
	}
	if strings.Contains(r.reports(), "the network is given back") {
		t.Fatalf("report %q", r.reports())
	}
}

// After a reboot pf is off and the journalled reference died with the kernel:
// recovery takes a fresh one, journals it and gives the old one back.
func TestRecoveryAfterRebootSwitchesPFOnWithAFreshToken(t *testing.T) {
	_, r := crashed(t, nil)
	r.pf.token = "5678"
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "recover", r.ev.list(), []string{"pf.enable", "j:active", "pf.release:1234", "pf.load:none", "pf.hooked", "j:blocked"})
	if rec := r.record(); rec == nil || rec.PFToken != "5678" {
		t.Fatalf("record %+v", rec)
	}
}

// After a mere broker crash the journalled reference is live; taking it
// again changes nothing and gives nothing back.
func TestRecoveryKeepsAnUnchangedToken(t *testing.T) {
	_, r := crashed(t, nil)
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	for _, e := range r.ev.list() {
		if e == "pf.release:1234" {
			t.Fatalf("the live reference was given back: %v", r.ev.list())
		}
	}
	if rec := r.record(); rec == nil || rec.PFToken != "1234" {
		t.Fatalf("record %+v", rec)
	}
}

func TestRecoveryFailsClosedWhenPFWillNotSwitchOn(t *testing.T) {
	_, r := crashed(t, nil)
	r.pf.set("enable", errors.New("pf refused"))
	err := r.m.Recover(nil)
	if !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "switching the filter on") {
		t.Fatalf("err %v", err)
	}
	if p := r.m.State().Phase; p != privileged.PhaseBlocked {
		t.Fatalf("phase %s", p)
	}
	for _, e := range r.ev.list() {
		if e == "pf.load:none" {
			t.Fatalf("the filter was loaded: %v", r.ev.list())
		}
	}
}

func TestRecoveryFailsWhenTheAnchorIsNotEvaluated(t *testing.T) {
	_, r := crashed(t, nil)
	r.pf.set("hooked", errors.New("not hooked"))
	err := r.m.Recover(nil)
	if !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "the filter is not evaluated") {
		t.Fatalf("err %v", err)
	}
	if p := r.m.State().Phase; p != privileged.PhaseBlocked {
		t.Fatalf("phase %s", p)
	}
}

// A fresh reference the journal did not take is not the record's: it goes
// back, and the journalled one stays.
func TestRecoveryGivesBackTheFreshTokenWhenTheJournalFails(t *testing.T) {
	_, r := crashed(t, nil)
	r.pf.token = "5678"
	failNthSync(t, 1)
	err := r.m.Recover(nil)
	if !errors.Is(err, privileged.ErrRestoreFailed) {
		t.Fatalf("err %v", err)
	}
	eq(t, "recover", r.ev.list(), []string{"pf.enable", "pf.release:5678"})
	if rec := r.record(); rec == nil || rec.PFToken != "1234" {
		t.Fatalf("record %+v", rec)
	}
}

// A startup recovery whose filter fails to load or verify is not finished
// (review H8): the retry reports it pending with its error until the filter
// is shown to be in place, nothing starts meanwhile, and only then does the
// retry answer pending with no error, which is when the broker says ready.
func TestRecoveryRetryVerifiesFilterBeforeAllowingStart(t *testing.T) {
	for _, tc := range []struct {
		phase Step
		fail  string
	}{{Active, "hooked"}, {Active, "load"}, {CaptureDown, "hooked"}, {CaptureDown, "load"}} {
		t.Run(string(tc.phase)+"/"+tc.fail, func(t *testing.T) {
			r := newRig(t, "", nil)
			journalAt(t, r, tc.phase)
			r.pf.set(tc.fail, errors.New("transient"))
			if err := r.m.Recover(nil); err == nil {
				t.Fatal("recovery succeeded with an unverified filter")
			}
			if got := r.m.State(); got.Phase != privileged.PhaseBlocked || !got.Pending {
				t.Fatalf("state while pending %+v, want blocked and pending (review F6 4)", got)
			}
			if _, err := r.m.Start("test", sess, spec("proxy", "respect-rules")); err == nil || !strings.Contains(err.Error(), "recovering the filter") {
				t.Fatalf("start during recovery: %v", err)
			}
			// Still failing: pending, with the cause, and not ready.
			if pending, err := r.m.RetryRestore(); !pending || err == nil {
				t.Fatalf("unverified retry reported pending=%v, err=%v", pending, err)
			}
			r.pf.set(tc.fail, nil)
			if pending, err := r.m.RetryRestore(); !pending || err != nil {
				t.Fatalf("verified retry reported pending=%v, err=%v", pending, err)
			}
			// Finished: a later retry has nothing to do.
			if pending, err := r.m.RetryRestore(); pending || err != nil {
				t.Fatalf("retry after recovery: pending=%v, err=%v", pending, err)
			}
			want := privileged.PhaseRecovering
			if tc.phase == CaptureDown {
				want = privileged.PhaseOff
			}
			if got := r.m.State(); got.Phase != want || got.Pending {
				t.Fatalf("state after retry %+v, want %s and not pending", got, want)
			}
			if tc.phase == Active {
				// The recovered session may now come back.
				if _, err := r.m.Start("test", sess, spec("proxy", "respect-rules")); err != nil {
					t.Fatalf("resume after recovery: %v", err)
				}
			}
		})
	}
}

// failJournalRead makes the journal unreadable the way a sharing violation
// does (review C6) until the returned function is called.
func failJournalRead(t *testing.T, err error) (heal func()) {
	t.Helper()
	read := journalRead
	var mu sync.Mutex
	failing := true
	journalRead = func(path string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if failing {
			return nil, err
		}
		return read(path)
	}
	t.Cleanup(func() { journalRead = read })
	return func() {
		mu.Lock()
		defer mu.Unlock()
		failing = false
	}
}

// A journal that cannot be read at startup is not "no journal" (review C6):
// recovery stays pending, nothing starts and the retry is not ready until the
// record is read and its capture recovered.
func TestRecoveryRetriesAnUnreadableJournal(t *testing.T) {
	r := newRig(t, "", nil)
	journalAt(t, r, Active)
	heal := failJournalRead(t, errors.New("The process cannot access the file because it is being used by another process."))
	if err := r.m.Recover(nil); err == nil {
		t.Fatal("recovery over an unreadable journal succeeded")
	}
	// The pending recovery is in the state a status read and a drain see
	// (review F6 4), not the idle off it was published as before.
	if got := r.m.State(); got.Phase != privileged.PhaseRecovering || !got.Pending {
		t.Fatalf("state while pending %+v, want recovering and pending", got)
	}
	if _, err := r.m.Start("test", sess, spec("proxy", "respect-rules")); !errors.Is(err, privileged.ErrRestoreFailed) {
		t.Fatalf("start during recovery: %v", err)
	}
	if pending, err := r.m.RetryRestore(); !pending || err == nil {
		t.Fatalf("unreadable retry reported pending=%v, err=%v", pending, err)
	}
	heal()
	if pending, err := r.m.RetryRestore(); !pending || err != nil {
		t.Fatalf("readable retry reported pending=%v, err=%v", pending, err)
	}
	if pending, err := r.m.RetryRestore(); pending || err != nil {
		t.Fatalf("retry after recovery: pending=%v, err=%v", pending, err)
	}
	if got := r.m.State(); got.Phase != privileged.PhaseRecovering || got.Pending {
		t.Fatalf("state after retry %+v, want recovering for the session and not pending", got)
	}
	if r.pf.loaded() == "" {
		t.Fatal("the recovered capture's filter is not up")
	}
	// The recovered session takes its capture back.
	if _, err := r.m.Start("test", sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatalf("resume after recovery: %v", err)
	}
}

// An untrusted record waits for an administrator, not for a retry: the
// recovery fails and keeps the filter, and the retry has nothing to finish.
func TestRecoveryDoesNotRetryAnUntrustedJournal(t *testing.T) {
	r := newRig(t, "", nil)
	journalAt(t, r, Active)
	failJournalRead(t, fmt.Errorf("tun.json: %w: owner S-1-5-32-545", ErrUntrusted))
	if err := r.m.Recover(nil); err == nil {
		t.Fatal("recovery over an untrusted journal succeeded")
	}
	if pending, err := r.m.RetryRestore(); pending || err != nil {
		t.Fatalf("untrusted retry reported pending=%v, err=%v", pending, err)
	}
	for _, e := range r.ev.list() {
		if e == "pf.flush" {
			t.Fatalf("the filter was flushed: %v", r.ev.list())
		}
	}
}

// With no journal a stray filter is flushed; a flush that fails leaves the
// recovery pending until one succeeds (review C6).
func TestRecoveryRetriesAFailedStrayFlush(t *testing.T) {
	r := newRig(t, "", nil)
	r.pf.rules = "stray"
	r.pf.set("flush", errors.New("transient"))
	if err := r.m.Recover(nil); err == nil {
		t.Fatal("recovery with a failed flush succeeded")
	}
	if got := r.m.State(); got.Phase != privileged.PhaseRecovering || !got.Pending {
		t.Fatalf("state while pending %+v, want recovering and pending (review F6 4)", got)
	}
	if _, err := r.m.Start("test", sess, spec("proxy", "respect-rules")); !errors.Is(err, privileged.ErrRestoreFailed) {
		t.Fatalf("start during recovery: %v", err)
	}
	if pending, err := r.m.RetryRestore(); !pending || err == nil {
		t.Fatalf("failing retry reported pending=%v, err=%v", pending, err)
	}
	r.pf.set("flush", nil)
	if pending, err := r.m.RetryRestore(); !pending || err != nil {
		t.Fatalf("flushed retry reported pending=%v, err=%v", pending, err)
	}
	if r.pf.loaded() != "" {
		t.Fatalf("the stray filter is still up: %q", r.pf.loaded())
	}
	if got := r.m.State(); got.Phase != privileged.PhaseOff || got.Pending {
		t.Fatalf("state after recovery %+v, want off and not pending", got)
	}
	if pending, err := r.m.RetryRestore(); pending || err != nil {
		t.Fatalf("retry after recovery: pending=%v, err=%v", pending, err)
	}
	if _, err := r.m.Start("test", sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatalf("start after recovery: %v", err)
	}
}
