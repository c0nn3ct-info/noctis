package tun

import (
	"fmt"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

// A route whose removal failed during a Retry is kept in the record (review m1).
// Dropped at the first failure, it would be found by the next pin, taken for a
// foreign route, and never removed by any path.
func TestManagerKeepsARouteItCouldNotRemoveForTheNextTry(t *testing.T) {
	retry := func(t *testing.T) (*fakeRoute, *rig) {
		t.Helper()
		f := newFakeRoute(&events{})
		r := newRig(t, "", pinning(f))
		r.start()
		r.cap(0).die(nil)
		r.waitPhase(privileged.PhaseBlocked)
		f.failDelete = true
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		rec := r.record()
		if rec == nil || len(rec.StalePins) != 1 || rec.StalePins[0] != gwPin {
			t.Fatalf("the record after a failed removal: %+v", rec)
		}
		if !strings.Contains(r.reports(), "not removed") || !f.has("10.50.0.1", "en0") {
			t.Fatalf("reports %q, route there %v", r.reports(), f.has("10.50.0.1", "en0"))
		}
		f.failDelete = false
		return f, r
	}
	t.Run("a later stop removes it", func(t *testing.T) {
		f, r := retry(t)
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if len(f.table) != 0 || r.record() != nil {
			t.Fatalf("a stop left %v", f.table)
		}
	})
	t.Run("a recovery removes it", func(t *testing.T) {
		f, r := retry(t)
		second := newRig(t, r.dir, pinning(f))
		second.pf.rules = r.pf.loaded()
		if err := second.m.Recover(func(string) bool { return false }); err != nil {
			t.Fatal(err)
		}
		if len(f.table) != 0 {
			t.Fatalf("a recovery left %v", f.table)
		}
	})
	t.Run("a removal that fails again stays in the record", func(t *testing.T) {
		f, r := retry(t)
		f.failDelete = true
		r.pf.set("flush", fmt.Errorf("pf wedged"))
		if err := r.m.Stop(scope); err == nil {
			t.Fatal("stopped")
		}
		rec := r.record()
		if rec == nil || len(rec.StalePins) != 1 {
			t.Fatalf("the route was forgotten while still in the table: %+v", rec)
		}
		f.failDelete = false
		r.pf.set("flush", nil)
		if did, err := r.m.RetryRestore(); !did || err != nil {
			t.Fatalf("retry: %v %v", did, err)
		}
		if len(f.table) != 0 {
			t.Fatalf("the retried restore left %v", f.table)
		}
	})
}

// A resume on a new gateway that fails after it pinned (here the anchor reload is
// refused) must leave both the memory and the journal naming the new route
// (review m2, mutants M13 and M12): a stop, or a recovery after a crash at that
// point, then removes it.
func TestManagerResumeFailingAfterThePinStillRemovesIt(t *testing.T) {
	failed := func(t *testing.T) (*fakeRoute, *rig) {
		t.Helper()
		f := newFakeRoute(&events{})
		r := crashedPinned(t, f, nil)
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		f.setGateway("192.168.1.1")
		r.pf.set("load", fmt.Errorf("pf refused"))
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
			t.Fatal("resumed")
		}
		if !f.has("192.168.1.1", "en0") || f.has("10.50.0.1", "en0") {
			t.Fatalf("table %v", f.table)
		}
		r.pf.set("load", nil)
		return f, r
	}
	t.Run("stop", func(t *testing.T) {
		f, r := failed(t)
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if len(f.table) != 0 {
			t.Fatalf("a stop left %v", f.table)
		}
	})
	t.Run("recover after a crash", func(t *testing.T) {
		f, r := failed(t)
		if p := journalledPin(t, r); p == nil || p.Address != "192.168.1.1" {
			t.Fatalf("the journal names %+v", p)
		}
		second := newRig(t, r.dir, pinning(f))
		second.pf.rules = r.pf.loaded()
		if err := second.m.Recover(func(string) bool { return false }); err != nil {
			t.Fatal(err)
		}
		if len(f.table) != 0 {
			t.Fatalf("a recovery left %v", f.table)
		}
	})
}
