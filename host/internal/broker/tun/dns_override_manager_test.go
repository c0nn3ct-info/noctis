package tun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/privileged"
)

// fakeDNS is the broker's entry in the dynamic store: it is there from an apply
// until a restore, whichever broker made the call, and is logged in the rig's
// events so its order against the capture and the filter can be read.
type fakeDNS struct {
	mu                    sync.Mutex
	ev                    *events
	on                    bool
	applies, restores     int
	failApply, failRemove error
	// atApply is called with the override as the apply sees it, for a test that
	// looks at what is on disk at that moment.
	atApply func()
}

func (d *fakeDNS) apply(o DNSOverride) error {
	if o != WantedDNSOverride() {
		return fmt.Errorf("fake refuses %+v", o)
	}
	d.mu.Lock()
	hook := d.atApply
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.applies++
	d.ev.add("dns.set")
	if d.failApply != nil {
		return d.failApply
	}
	d.on = true
	return nil
}

func (d *fakeDNS) restore(o DNSOverride) error {
	if o != WantedDNSOverride() {
		return fmt.Errorf("fake refuses %+v", o)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.restores++
	d.ev.add("dns.remove")
	if d.failRemove != nil {
		return d.failRemove
	}
	d.on = false
	return nil
}

func (d *fakeDNS) isOn() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.on
}

func (d *fakeDNS) fail(apply, remove error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failApply, d.failRemove = apply, remove
}

// wire connects d to r's Manager and its event log.
func (d *fakeDNS) wire(r *rig) *rig {
	useOverrideOS(r.t, "darwin")
	d.mu.Lock()
	d.ev = r.ev
	d.mu.Unlock()
	r.m.cfg.OverrideDNS, r.m.cfg.RestoreDNS = d.apply, d.restore
	return r
}

func overridingRig(t *testing.T, d *fakeDNS, edit func(*ManagerConfig)) *rig {
	t.Helper()
	return d.wire(newRig(t, "", edit))
}

// crashedOverriding leaves what a broker that died while active would: an active
// record carrying the override, the entry in place, and a fresh broker over the
// same state (sharing the one store).
func crashedOverriding(t *testing.T, d *fakeDNS, edit func(*ManagerConfig)) *rig {
	t.Helper()
	first := overridingRig(t, d, nil)
	first.start()
	if rec := first.record(); rec == nil || rec.DNS == nil || *rec.DNS != WantedDNSOverride() || !d.isOn() {
		t.Fatalf("the active record %+v, entry on %v", rec, d.isOn())
	}
	r := d.wire(newRig(t, first.dir, edit))
	r.pf.rules = first.pf.loaded()
	return r
}

func index(t *testing.T, ev []string, want string, from int) int {
	t.Helper()
	for i := from; i < len(ev); i++ {
		if ev[i] == want {
			return i
		}
	}
	t.Fatalf("no %q after %d in %v", want, from, ev)
	return -1
}

// The override is in the record before it is in the store: a crash between the two
// leaves a record that names what may be there, never the reverse (the ruling).
// It comes after the anchor passes the utun and before capture-up.
func TestOverrideIsJournalledBeforeItIsWritten(t *testing.T) {
	d := &fakeDNS{}
	r := overridingRig(t, d, nil)
	var seen *Record
	d.atApply = func() {
		rec, err := Load(r.dir)
		if err != nil {
			t.Errorf("load: %v", err)
		}
		seen = rec
	}
	r.start()
	if seen == nil || seen.DNS == nil || *seen.DNS != WantedDNSOverride() || seen.Phase != FilterUp {
		t.Fatalf("the record when the entry was written: %+v", seen)
	}
	ev := r.ev.list()
	utun := index(t, ev, "pf.load:utun4", 0)
	set := index(t, ev, "dns.set", utun)
	index(t, ev, "j:capture-up", set)
	if rec := r.record(); rec == nil || rec.DNS == nil || r.m.State().Phase != privileged.PhaseActive {
		t.Fatalf("active record %+v", rec)
	}
}

// Stop: the capture goes, the route leaves it, the entry is removed, and only then
// is the anchor flushed; the record is gone.
func TestStopRemovesTheOverrideBeforeTheFilterIsLifted(t *testing.T) {
	d := &fakeDNS{}
	r := overridingRig(t, d, nil)
	r.start()
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	ev := r.ev.list()
	stop := index(t, ev, "capture.stop", 0)
	rm := index(t, ev, "dns.remove", stop)
	index(t, ev, "pf.flush", rm)
	if d.isOn() || r.record() != nil || r.m.State().Phase != privileged.PhaseOff {
		t.Fatal("a stop left the override or the record")
	}
}

func TestOwnerDeathRemovesTheOverride(t *testing.T) {
	d := &fakeDNS{}
	r := overridingRig(t, d, nil)
	r.start()
	r.m.OwnerGone(scope)
	if d.isOn() || r.record() != nil {
		t.Fatalf("owner death left the override (on %v)", d.isOn())
	}
}

// A blocked capture keeps the override: the system's DNS then points at a capture
// that is down, so lookups fail, and nothing resolves outside. A retry converges
// it again, a stop removes it.
func TestBlockedKeepsTheOverrideAndRetryAndStopHandleIt(t *testing.T) {
	blocked := func(t *testing.T) (*fakeDNS, *rig) {
		t.Helper()
		d := &fakeDNS{}
		r := overridingRig(t, d, nil)
		r.start()
		r.cap(0).die(nil)
		r.waitPhase(privileged.PhaseBlocked)
		if !d.isOn() || r.record() == nil || r.record().DNS == nil || d.restores != 0 {
			t.Fatalf("blocked: on %v, record %+v, restores %d", d.isOn(), r.record(), d.restores)
		}
		return d, r
	}
	t.Run("retry", func(t *testing.T) {
		d, r := blocked(t)
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		if !d.isOn() || d.applies != 2 || d.restores != 0 || r.record().DNS == nil {
			t.Fatalf("retry: on %v, applies %d, restores %d", d.isOn(), d.applies, d.restores)
		}
	})
	t.Run("stop", func(t *testing.T) {
		d, r := blocked(t)
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		if d.isOn() || r.record() != nil {
			t.Fatal("a stop of a blocked capture left the override")
		}
	})
	t.Run("a retry that fails stays blocked with the override", func(t *testing.T) {
		d, r := blocked(t)
		r.pf.set("load", fmt.Errorf("pf refused"))
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
			t.Fatal("resumed")
		}
		if !d.isOn() || r.record().DNS == nil || r.m.State().Phase != privileged.PhaseBlocked {
			t.Fatalf("a failed retry: on %v, %+v", d.isOn(), r.record())
		}
		r.pf.set("load", nil)
		if err := r.m.Stop(scope); err != nil || d.isOn() {
			t.Fatalf("stop: %v (on %v)", err, d.isOn())
		}
	})
}

// A record written by a broker without the override (an older one, or one whose
// config had none) is brought to it by a resume, journalled first.
func TestResumeJournalsAnOverrideTheRecordLacked(t *testing.T) {
	first := newRig(t, "", nil)
	first.start()
	if first.record().DNS != nil {
		t.Fatal("the first broker journalled an override it was not given")
	}
	d := &fakeDNS{}
	r := d.wire(newRig(t, first.dir, nil))
	r.pf.rules = first.pf.loaded()
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	var seen *Record
	d.atApply = func() { seen, _ = Load(r.dir) }
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
		t.Fatal(err)
	}
	if seen == nil || seen.DNS == nil || !d.isOn() || r.record().DNS == nil {
		t.Fatalf("record at the write %+v, on %v", seen, d.isOn())
	}
}

// The resume carries the record it journalled into the in-memory one. Without
// that, a resume that fails after the write (here at capture-up) leaves a Manager
// whose record does not name the entry, and the next Stop overwrites the journal
// without it and never removes the key: mode 3 is off and the system's DNS points
// at a dead address.
func TestFailedResumeOfAnOlderRecordStillRemovesTheOverrideOnStop(t *testing.T) {
	first := newRig(t, "", nil)
	first.start()
	d := &fakeDNS{}
	r := d.wire(newRig(t, first.dir, nil))
	r.pf.rules = first.pf.loaded()
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	// The resume's records: blocked (the override journalled), then capture-up.
	failNthSync(t, 3)
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
		t.Fatal("resumed")
	}
	if !d.isOn() {
		t.Fatal("the failure came before the write; the test does not reach the line it pins")
	}
	if rec := r.record(); rec == nil || rec.DNS == nil {
		t.Fatalf("the journal after the failed resume: %+v", rec)
	}
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if d.isOn() || r.record() != nil {
		t.Fatalf("a stop after a failed resume left the key: on %v", d.isOn())
	}
}

func TestOverrideIsRemovedOnEveryRecoveryPath(t *testing.T) {
	t.Run("grace expiry", func(t *testing.T) {
		d := &fakeDNS{}
		r := crashedOverriding(t, d, func(c *ManagerConfig) { c.Grace = 10 * time.Millisecond })
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		r.waitPhase(privileged.PhaseOff)
		if d.isOn() || r.record() != nil {
			t.Fatal("the grace end left the crashed broker's override")
		}
	})
	t.Run("recover with the owner gone", func(t *testing.T) {
		d := &fakeDNS{}
		r := crashedOverriding(t, d, nil)
		if err := r.m.Recover(func(string) bool { return false }); err != nil {
			t.Fatal(err)
		}
		if d.isOn() || r.m.State().Phase != privileged.PhaseOff {
			t.Fatal("recover left the override")
		}
	})
	t.Run("recover with an owner who may return keeps it, and a resume holds it", func(t *testing.T) {
		d := &fakeDNS{}
		r := crashedOverriding(t, d, nil)
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if !d.isOn() || r.m.State().Phase != privileged.PhaseRecovering {
			t.Fatalf("recovering: on %v, %v", d.isOn(), r.m.State())
		}
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		if !d.isOn() || r.record().DNS == nil {
			t.Fatal("the resume lost the override")
		}
		if err := r.m.Stop(scope); err != nil || d.isOn() {
			t.Fatalf("stop: %v (on %v)", err, d.isOn())
		}
	})
	t.Run("recover finds a teardown in progress", func(t *testing.T) {
		d := &fakeDNS{}
		r := crashedOverriding(t, d, nil)
		rec := r.record()
		rec.Phase = Stopping
		j, err := Open(r.dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Advance(*rec); err != nil {
			t.Fatal(err)
		}
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if d.isOn() || r.record() != nil {
			t.Fatal("a recovered teardown left the override")
		}
	})
	t.Run("crash before capture-up", func(t *testing.T) {
		d := &fakeDNS{on: true}
		r := d.wire(newRig(t, "", nil))
		// A record as the broker leaves it when it dies after journalling the
		// override: filter-up, the utun and the override journalled.
		j, err := Open(r.dir)
		if err != nil {
			t.Fatal(err)
		}
		rec := Record{Session: sess, OwnerUID: -1, Phase: Preparing, Spec: spec("proxy", "respect-rules")}
		if err := j.Advance(rec); err != nil {
			t.Fatal(err)
		}
		want := WantedDNSOverride()
		rec.Phase, rec.PFToken, rec.Interface, rec.DNS = FilterUp, "1234", "utun4", &want
		if err := j.Advance(rec); err != nil {
			t.Fatal(err)
		}
		r.pf.rules = "pass out quick on lo0 all no state\nblock return out quick inet all\nblock return out quick inet6 all\n"
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if d.isOn() || r.record() != nil {
			t.Fatal("recovery of a filter-up record left the override")
		}
	})
	t.Run("a record with no phase of its own to resume from still removes it", func(t *testing.T) {
		d := &fakeDNS{on: true}
		r := d.wire(newRig(t, "", nil))
		j, err := Open(r.dir)
		if err != nil {
			t.Fatal(err)
		}
		want := WantedDNSOverride()
		rec := Record{Session: sess, OwnerUID: -1, Phase: Preparing, PFToken: "1234", DNS: &want, Spec: spec("proxy", "respect-rules")}
		for _, p := range []Step{Preparing, FilterUp, CaptureUp, Active, Stopping, CaptureDown} {
			rec.Phase = p
			if err := j.Advance(rec); err != nil {
				t.Fatal(err)
			}
		}
		d.fail(nil, errors.New("scutil wedged"))
		if err := r.m.Recover(nil); err == nil || !errors.Is(err, privileged.ErrRestoreFailed) {
			t.Fatalf("recover: %v", err)
		}
		// The filter is kept and the record still names the override.
		if r.pf.loaded() == "" && r.ev.has("pf.flush") || r.record() == nil || r.record().DNS == nil {
			t.Fatalf("events %v, record %+v", r.ev.list(), r.record())
		}
		d.fail(nil, nil)
		if did, err := r.m.RetryRestore(); !did || err != nil {
			t.Fatalf("retry: %v %v", did, err)
		}
		if d.isOn() || r.record() != nil {
			t.Fatal("the retried restore left the override")
		}
	})
	t.Run("orphan sweep then retry", func(t *testing.T) {
		d := &fakeDNS{}
		first := overridingRig(t, d, nil)
		first.start()
		rec := first.record()
		rec.Phase = Stopping
		j, err := Open(first.dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Advance(*rec); err != nil {
			t.Fatal(err)
		}
		unixPS(t)
		r := d.wire(newRig(t, first.dir, func(c *ManagerConfig) {
			c.CaptureCore, c.CaptureDir, c.PS = testCore, testDir, psSays(psOutput, nil)
		}))
		s := &sweepSeams{alive: map[int]bool{412: true, 418: true}}
		s.install(t, r.ev)
		r.pf.rules = first.pf.loaded()
		s.setStubborn(true)
		if err := r.m.Recover(nil); err == nil {
			t.Fatal("recovered with a core alive")
		}
		if !d.isOn() {
			t.Fatal("the override went while a core may still route through its utun")
		}
		s.setStubborn(false)
		if did, err := r.m.RetryRestore(); !did || err != nil {
			t.Fatalf("retry: %v %v", did, err)
		}
		if d.isOn() || r.record() != nil {
			t.Fatal("the retried restore left the override")
		}
	})
}

// A start that fails after the override is journalled or written rolls it back.
// The journal refuses each forward step in turn (every second sync is a file
// fsync): wherever it stops, the entry is gone and the filter lifted, or the start
// went through.
func TestRollbackBeforeActiveRemovesTheOverride(t *testing.T) {
	failed := 0
	for n := 1; n <= 15; n += 2 {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			d := &fakeDNS{}
			r := overridingRig(t, d, nil)
			failNthSync(t, n)
			if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
				return
			}
			failed++
			// A start refused at its first record touched nothing, so there is nothing to lift.
			touched := len(r.ev.list()) > 0
			if d.isOn() || touched && !r.ev.has("pf.flush") || r.m.State().Phase != privileged.PhaseOff {
				t.Fatalf("on %v, events %v", d.isOn(), r.ev.list())
			}
		})
	}
	if failed < 5 {
		t.Fatalf("only %d of the journal steps were refused; the loop does not reach them", failed)
	}
	t.Run("a rollback that cannot remove it keeps the filter", func(t *testing.T) {
		d := &fakeDNS{}
		r := overridingRig(t, d, nil)
		d.fail(nil, errors.New("scutil wedged"))
		failNthSync(t, 7) // capture-up
		_, err := r.m.Start(scope, sess, spec("proxy", "respect-rules"))
		if err == nil || !errors.Is(err, privileged.ErrRestoreFailed) {
			t.Fatalf("start: %v", err)
		}
		if !d.isOn() || r.ev.has("pf.flush") {
			t.Fatalf("on %v, events %v", d.isOn(), r.ev.list())
		}
	})
}

// A restore that fails keeps the filter loaded and the override in the record, so
// the teardown is retried (the recover op, the owner's Stop) and the machine is
// never open with its DNS pointing at a dead capture.
func TestRestoreFailureKeepsTheFilterAndTheRecord(t *testing.T) {
	d := &fakeDNS{}
	r := overridingRig(t, d, nil)
	r.start()
	d.fail(nil, errors.New("scutil wedged"))
	err := r.m.Stop(scope)
	if err == nil || !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "restoring the system's DNS") {
		t.Fatalf("stop: %v", err)
	}
	if r.ev.has("pf.flush") || r.pf.loaded() == "" || r.m.State().Phase != privileged.PhaseBlocked {
		t.Fatalf("filter lifted: events %v", r.ev.list())
	}
	if rec := r.record(); rec == nil || rec.DNS == nil || rec.Phase != Stopping {
		t.Fatalf("record %+v", rec)
	}
	d.fail(nil, nil)
	if did, err := r.m.RetryRestore(); !did || err != nil {
		t.Fatalf("retry: %v %v", did, err)
	}
	if d.isOn() || r.record() != nil || !r.ev.has("pf.flush") {
		t.Fatal("the retried restore did not finish")
	}
}

// A write that fails is reported; the capture goes on with the system's DNS as it
// was, and the record still names the entry so a stop removes whatever is there.
func TestFailedOverrideIsReportedAndTheCaptureGoesOn(t *testing.T) {
	d := &fakeDNS{}
	d.fail(errors.New("scutil refused"), nil)
	r := overridingRig(t, d, nil)
	r.start()
	if !strings.Contains(r.reports(), "not pointed at the capture") || r.m.State().Phase != privileged.PhaseActive {
		t.Fatalf("reports %q, phase %v", r.reports(), r.m.State().Phase)
	}
	if rec := r.record(); rec == nil || rec.DNS == nil {
		t.Fatalf("record %+v", rec)
	}
	if err := r.m.Stop(scope); err != nil || d.restores != 1 {
		t.Fatalf("stop: %v, restores %d", err, d.restores)
	}
}

// The owner is told: a failed write is in the capture's state as a one-line,
// sanitised warning, so a session that reads Active while lookups by name fail
// has its reason on the client side. A write that works clears it, and a stop
// leaves none behind.
func TestFailedOverrideIsInTheStateForTheOwner(t *testing.T) {
	d := &fakeDNS{}
	d.fail(errors.New("scutil: exit status 1:\x1b[31m denied\nsecond line"), nil)
	r := overridingRig(t, d, nil)
	info := r.start()
	if !strings.HasPrefix(info.Warning, "The system's DNS was not pointed at the capture") ||
		strings.ContainsAny(info.Warning, "\n\x1b") || !strings.Contains(info.Warning, "denied") {
		t.Fatalf("warning %q", info.Warning)
	}
	if got := r.m.State().Warning; got != info.Warning {
		t.Fatalf("state warning %q", got)
	}
	// A retry whose write works carries none.
	r.cap(0).die(nil)
	r.waitPhase(privileged.PhaseBlocked)
	if w := r.m.State().Warning; w != "" {
		t.Fatalf("a blocked capture carries the warning %q", w)
	}
	d.fail(nil, nil)
	if info, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil || info.Warning != "" {
		t.Fatalf("retry: %+v %v", info, err)
	}
	// A failed write on the way up and a stop: nothing is left to warn about.
	d.fail(errors.New("again"), nil)
	if err := r.m.Stop(scope); err != nil {
		t.Fatal(err)
	}
	if w := r.m.State().Warning; w != "" {
		t.Fatalf("an off capture carries the warning %q", w)
	}
	// A resume whose write fails says so too.
	r2 := overridingRig(t, d, nil)
	r2.start()
	r2.cap(0).die(nil)
	r2.waitPhase(privileged.PhaseBlocked)
	if info, err := r2.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil || !strings.Contains(info.Warning, "again") {
		t.Fatalf("resume: %+v %v", info, err)
	}
}

// The cause is scutil's output, so it is cut: the owner's line stays a line.
func TestDNSWarningIsCut(t *testing.T) {
	got := dnsWarning(errors.New(strings.Repeat("x", 500)))
	if n := len([]rune(got)); n > 330 || !strings.HasSuffix(got, "…") {
		t.Fatalf("%d runes: %q", n, got)
	}
}

// With no record to name the entry (a journal that was never written, lost, or
// corrupt) the broker removes its own key at start all the same.
func TestRecoverWithNoRecordRemovesTheStrayOverride(t *testing.T) {
	t.Run("no record", func(t *testing.T) {
		d := &fakeDNS{on: true}
		r := d.wire(newRig(t, "", nil))
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if d.isOn() || d.restores != 1 {
			t.Fatalf("on %v, restores %d", d.isOn(), d.restores)
		}
	})
	t.Run("a corrupt record", func(t *testing.T) {
		d := &fakeDNS{on: true}
		r := d.wire(newRig(t, "", nil))
		if err := os.WriteFile(filepath.Join(r.dir, journalFile), []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		if d.isOn() {
			t.Fatal("a corrupt journal left the override")
		}
	})
	// The key goes before the anchor is flushed, the order every teardown keeps:
	// a flush first would leave a window of clear-text DNS to 172.19.0.2 via en0.
	t.Run("the key goes before the anchor is flushed", func(t *testing.T) {
		d := &fakeDNS{on: true}
		r := d.wire(newRig(t, "", nil))
		r.pf.rules = "block all\n"
		if err := r.m.Recover(nil); err != nil {
			t.Fatal(err)
		}
		ev := r.ev.list()
		index(t, ev, "pf.flush", index(t, ev, "dns.remove", 0))
	})
	for _, c := range []struct {
		name    string
		corrupt bool
	}{{"no record", false}, {"a corrupt record", true}} {
		// A removal that fails keeps the anchor: fail-closed beats clear-text DNS.
		// The state is one `noctis recover` can retry, and nothing starts meanwhile.
		t.Run("a removal that fails keeps the anchor and can be retried: "+c.name, func(t *testing.T) {
			d := &fakeDNS{on: true}
			d.fail(nil, errors.New("scutil wedged"))
			r := d.wire(newRig(t, "", nil))
			r.pf.rules = "block all\n"
			if c.corrupt {
				if err := os.WriteFile(filepath.Join(r.dir, journalFile), []byte("{not json"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := r.m.Recover(nil)
			if err == nil || !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "restoring the system's DNS") {
				t.Fatalf("recover: %v", err)
			}
			if r.ev.has("pf.flush") || r.pf.loaded() == "" || !d.isOn() || r.m.State().Phase != privileged.PhaseBlocked {
				t.Fatalf("the anchor was lifted: events %v, phase %v", r.ev.list(), r.m.State().Phase)
			}
			if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); !errors.Is(err, privileged.ErrRestoreFailed) {
				t.Fatalf("a start over a stuck key: %v", err)
			}
			d.fail(nil, nil)
			if did, err := r.m.RetryRestore(); !did || err != nil {
				t.Fatalf("retry: %v %v", did, err)
			}
			ev := r.ev.list()
			if d.isOn() || r.m.State().Phase != privileged.PhaseOff {
				t.Fatalf("the retry left the key: on %v, phase %v", d.isOn(), r.m.State().Phase)
			}
			index(t, ev, "pf.flush", index(t, ev, "dns.remove", 0))
			if did, err := r.m.RetryRestore(); did || err != nil {
				t.Fatalf("nothing is left to retry: %v %v", did, err)
			}
		})
	}
	t.Run("a Manager with no override touches nothing", func(t *testing.T) {
		d := &fakeDNS{on: true}
		r := newRig(t, "", nil)
		d.ev = r.ev
		if err := r.m.Recover(nil); err != nil || d.restores != 0 {
			t.Fatalf("recover: %v, restores %d", err, d.restores)
		}
	})
}

// A broker going away on purpose leaves the override, the filter and the record
// for the next one, like the pin: the next broker's grace or the owner's return
// settles it.
func TestShutdownLeavesTheOverrideForTheNextBroker(t *testing.T) {
	d := &fakeDNS{}
	r := overridingRig(t, d, nil)
	r.start()
	if err := r.m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if !d.isOn() || d.restores != 0 || r.record() == nil || r.record().DNS == nil {
		t.Fatalf("shutdown: on %v, restores %d", d.isOn(), d.restores)
	}
}

func TestWantDNSJournalsSelectedOverrideBeforeApply(t *testing.T) {
	useOverrideOS(t, "linux")
	want := DNSOverride{Backend: DNSBackendResolved, Link: CaptureIface, Address: DNSOverrideAddress}
	r := newRig(t, "", nil)
	r.m.cfg.WantDNS = func() (DNSOverride, error) {
		r.ev.add("dns.want")
		return want, nil
	}
	r.m.cfg.OverrideDNS = func(got DNSOverride) error {
		r.ev.add("dns.apply")
		seen, err := Load(r.dir)
		if err != nil || seen == nil || seen.Phase != FilterUp || !reflect.DeepEqual(seen.DNS, &want) || !reflect.DeepEqual(got, want) {
			t.Fatalf("at apply: got %+v, record %+v, err %v", got, seen, err)
		}
		return nil
	}
	r.start()
	events := r.ev.list()
	index(t, events, "dns.apply", index(t, events, "dns.want", 0))
}

func TestWantDNSFailureLeavesCaptureActive(t *testing.T) {
	r := newRig(t, "", nil)
	r.m.cfg.WantDNS = func() (DNSOverride, error) { return DNSOverride{}, errors.New("cannot read resolv.conf") }
	r.m.cfg.OverrideDNS = func(DNSOverride) error { t.Fatal("applied after selection failed"); return nil }
	r.start()
	if r.m.State().Phase != privileged.PhaseActive || r.record().DNS != nil || !strings.Contains(r.reports(), "cannot read resolv.conf") {
		t.Fatalf("state %+v, report %q", r.m.State(), r.reports())
	}
}

func TestRecoveryRefusesForeignDNSBeforeCallbacks(t *testing.T) {
	useOverrideOS(t, "linux")
	r := newRig(t, "", nil)
	r.m.cfg.WantDNS = func() (DNSOverride, error) { t.Fatal("selected DNS"); return DNSOverride{}, nil }
	fail := func(DNSOverride) error { t.Fatal("called a DNS backend"); return nil }
	r.m.cfg.OverrideDNS, r.m.cfg.RestoreDNS = fail, fail
	data := []byte(`{"Phase":"stopping","DNS":{"Key":"State:/Network/Service/NoctisTun/DNS","Address":"172.19.0.2"}}`)
	if err := os.WriteFile(filepath.Join(r.dir, journalFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Recover(nil); err == nil {
		t.Fatal("accepted a foreign record")
	}
}
