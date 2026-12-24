package tun

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

// pinRig is a rig whose resolvers include the gateway, so every capture is
// pinned; the unpin is recorded.
func pinRig(t *testing.T) *rig {
	t.Helper()
	var r *rig
	r = newRig(t, "", func(c *ManagerConfig) {
		c.Resolvers = func() ([]netip.Addr, error) { return addrs(t, "10.50.0.1"), nil }
		c.UnpinGateway = func(ScopedRoute) error { r.ev.add("unpin"); return nil }
		c.PinGateway = func([]netip.Addr) (*ScopedRoute, error) {
			r.ev.add("pin")
			return &ScopedRoute{Address: "10.50.0.1", Interface: "en0", Added: true}, nil
		}
	})
	return r
}

// A state directory that cannot be opened means nothing is touched: the journal
// leads (§2), so without it there is no filter, no capture, no pin.
func TestStartWithAnUnopenableStateDir(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, file, nil)
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("started without a journal")
	}
	if l := r.ev.list(); len(l) != 0 || r.built() != 0 {
		t.Fatalf("touched: %v, %d captures", l, r.built())
	}
	if s := r.m.State(); s.Phase != privileged.PhaseOff {
		t.Fatalf("state %+v", s)
	}
}

// The pin is journalled before anything else can fail, so a start whose journal
// then fails rolls the route back: a pin nobody wrote down would stay for good.
func TestStartPinJournalFailureRemovesThePin(t *testing.T) {
	r := pinRig(t)
	failNthSync(t, 5) // preparing is 1-2, filter-up 3-4, the pin's filter-up 5
	_, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
	if err == nil || !strings.Contains(err.Error(), "journal filter-up") {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"pin", "unpin", "capture.stop", "pf.flush", "pf.release:1234"} {
		if !r.ev.has(want) {
			t.Errorf("no %q in %v", want, r.ev.list())
		}
	}
	if s := r.m.State(); s.Phase != privileged.PhaseOff {
		t.Fatalf("state %+v", s)
	}
}

// A retry that cannot write its block entry stops the new core again and stays
// blocked, the filter as it was.
func TestRetryBlockJournalFailureStopsTheNewCore(t *testing.T) {
	r := pinRig(t)
	r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	anchor := r.pf.loaded()
	n := len(r.ev.list())
	failNthSync(t, 1)
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil || !strings.Contains(err.Error(), "journal blocked") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(strings.Join(r.ev.since(n), " "), "capture.stop") {
		t.Fatalf("the new core was left running: %v", r.ev.since(n))
	}
	if s := r.m.State(); s.Phase != privileged.PhaseBlocked || r.pf.loaded() != anchor {
		t.Fatalf("state %+v, filter kept %v", s, r.pf.loaded() == anchor)
	}
}

// A retry that cannot journal the active step stops its core and stays blocked.
func TestRetryActiveJournalFailureStaysBlocked(t *testing.T) {
	r := newRig(t, "", nil)
	r.start()
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	n := len(r.ev.list())
	failNthSync(t, 3) // capture-up is 1-2, active 3
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil || !strings.Contains(err.Error(), "journal active") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(strings.Join(r.ev.since(n), " "), "capture.stop") {
		t.Fatalf("the new core was left running: %v", r.ev.since(n))
	}
	if s := r.m.State(); s.Phase != privileged.PhaseBlocked {
		t.Fatalf("state %+v", s)
	}
}

// A journalled DNS entry that this system's backend would not accept is not
// handed to it: a retry refuses it and stays blocked, and a stop keeps the
// filter rather than guess at what to restore.
func TestForeignJournalledDNSIsNeverApplied(t *testing.T) {
	d := &fakeDNS{}
	r := overridingRig(t, d, nil)
	r.start()
	if !d.isOn() {
		t.Fatal("the override was not applied")
	}
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	applies := d.applies
	useOverrideOS(t, "linux") // the record names a darwin entry
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil || !strings.Contains(err.Error(), "invalid DNS override") {
		t.Fatalf("retry: %v", err)
	}
	if d.applies != applies {
		t.Fatal("a refused override was applied again")
	}
	if r.m.State().Phase != privileged.PhaseBlocked {
		t.Fatalf("state %+v", r.m.State())
	}

	anchor := r.pf.loaded()
	if err := r.m.Stop(scope); !errors.Is(err, privileged.ErrRestoreFailed) {
		t.Fatalf("stop: %v", err)
	}
	if d.restores != 0 || r.pf.loaded() != anchor {
		t.Fatalf("restores %d, filter kept %v", d.restores, r.pf.loaded() == anchor)
	}
}

// A teardown that went past the capture's end is retried from there: its route
// cleanup runs again, and while that fails the filter stays.
func TestRetryRestoreCleansRoutesAgain(t *testing.T) {
	stuck := false
	r := newRig(t, "", func(c *ManagerConfig) {
		c.CleanRoutes = func() error {
			if stuck {
				return errors.New("2 routing rule(s) of the capture are still in place")
			}
			return nil
		}
	})
	r.start()
	anchor := r.pf.loaded()
	r.pf.set("flush", errors.New("pf wedged"))
	if err := r.m.Stop(scope); !errors.Is(err, privileged.ErrRestoreFailed) {
		t.Fatalf("stop: %v", err)
	}
	stuck = true
	did, err := r.m.RetryRestore()
	if !did || err == nil || !strings.Contains(err.Error(), "still in place") {
		t.Fatalf("retry with the rules left: %v, %v", did, err)
	}
	if r.pf.loaded() != anchor {
		t.Fatal("the filter went while routing rules were left")
	}
	stuck = false
	r.pf.set("flush", nil)
	if did, err := r.m.RetryRestore(); !did || err != nil {
		t.Fatalf("retry: %v, %v", did, err)
	}
	if r.pf.loaded() != "" || r.m.State().Phase != privileged.PhaseOff {
		t.Fatal("not restored")
	}
}

// When pf was switched off and the new reference cannot be journalled, the
// reference just taken is given back, and if that fails too it is said: the
// old reference stays the one on record.
func TestGuardTokenNotJournalledIsGivenBack(t *testing.T) {
	r, _ := guardRig(t, 0, false)
	r.start()
	r.waitPhase(privileged.PhaseActive)
	r.pf.off = true
	r.pf.token = "5678"
	r.pf.set("release", errors.New("pfctl: no such token"))
	failNthSync(t, 1)
	n := len(r.ev.list())
	r.m.checkFilter()
	if got := strings.Join(r.ev.since(n), " "); !strings.Contains(got, "pf.release:5678") {
		t.Fatalf("the new reference was not given back: %q", got)
	}
	rep := r.reports()
	if !strings.Contains(rep, "pf's enable reference was not given back") || !strings.Contains(rep, "could not be switched on again") {
		t.Fatalf("reports %q", rep)
	}
	if rec := r.record(); rec == nil || rec.PFToken != "1234" {
		t.Fatalf("record %+v", rec)
	}
}
