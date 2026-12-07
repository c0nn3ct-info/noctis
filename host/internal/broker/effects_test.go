package broker

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"noctis/internal/journal"
	"noctis/internal/privileged"
	"noctis/internal/systemproxy"
)

// fakeSP is an in-memory systemproxy backend over a couple of services, so the
// broker's apply/verify/restore runs end to end without a machine.
type fakeSP struct {
	supported    bool
	services     []systemproxy.Service
	failApply    map[string]error
	failRead     map[string]error
	failRestore  map[string]error
	failBaseline error
	rename       bool // Desired renames each service, so Verify finds no step
	perUser      bool // the settings belong to a login session, not the machine
}

func newFakeSP() *fakeSP {
	return &fakeSP{supported: true, services: []systemproxy.Service{
		{Name: "Wi-Fi", ID: "Wi-Fi", Bypass: []string{"*.local"}},
		{Name: "Ethernet", ID: "Ethernet", Bypass: []string{"*.local"}},
	}}
}

func (f *fakeSP) Capabilities(context.Context) systemproxy.Capabilities {
	if !f.supported {
		return systemproxy.Capabilities{Reason: "fake is off"}
	}
	return systemproxy.Capabilities{Supported: true, Backend: "fake", Scope: "fake services", PerUser: f.perUser}
}

func (f *fakeSP) ReadBaseline(context.Context) (*systemproxy.Baseline, error) {
	if f.failBaseline != nil {
		return nil, f.failBaseline
	}
	out := make([]systemproxy.Service, len(f.services))
	copy(out, f.services)
	return &systemproxy.Baseline{Services: out}, nil
}

func (f *fakeSP) Desired(baseline *systemproxy.Baseline, intent systemproxy.Intent) []systemproxy.Service {
	out := make([]systemproxy.Service, len(baseline.Services))
	for i, s := range baseline.Services {
		n := s
		p := systemproxy.Proxy{Server: intent.HTTPHost, Port: intent.HTTPPort, Enabled: true}
		n.Web, n.SecureWeb = p, p
		n.Bypass = append([]string{"127.0.0.1"}, intent.ExtraBypass...)
		if f.rename {
			n.Name += "-renamed"
		}
		out[i] = n
	}
	return out
}

func (f *fakeSP) find(name string) int {
	for i := range f.services {
		if f.services[i].Name == name {
			return i
		}
	}
	return -1
}

func (f *fakeSP) ApplyService(_ context.Context, want systemproxy.Service) (systemproxy.Service, error) {
	if err := f.failApply[want.Name]; err != nil {
		return systemproxy.Service{}, err
	}
	if i := f.find(want.Name); i >= 0 {
		f.services[i] = want
	}
	return want, nil
}

func (f *fakeSP) ReadService(_ context.Context, name string) (systemproxy.Service, error) {
	if err := f.failRead[name]; err != nil {
		return systemproxy.Service{}, err
	}
	if i := f.find(name); i >= 0 {
		return f.services[i], nil
	}
	return systemproxy.Service{}, errors.New("no such service")
}

func (f *fakeSP) RestoreService(_ context.Context, want systemproxy.Service) (systemproxy.Service, error) {
	if err := f.failRestore[want.Name]; err != nil {
		return systemproxy.Service{}, err
	}
	if i := f.find(want.Name); i >= 0 {
		f.services[i] = want
	}
	return want, nil
}

var proxySpec = privileged.ProxySpec{HTTPHost: "127.0.0.1", HTTPPort: 1081, Bypass: []string{"*.local"}}

func TestApplyStatusRestore(t *testing.T) {
	sp := newFakeSP()
	e := NewSystemEffects(sp, t.TempDir())
	if err := e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"}); err != nil {
		t.Fatal(err)
	}
	if err := e.ApplyProxy("m", proxySpec); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// The machine now points at the listener.
	if sp.services[0].Web.Server != "127.0.0.1" || !sp.services[0].Web.Enabled {
		t.Errorf("apply did not point Wi-Fi: %+v", sp.services[0].Web)
	}
	// Status shows the scope with a proxy applied.
	info, _ := e.Status()
	if len(info.Scopes) != 1 || info.Scopes[0].Applied != "proxy" || info.Scopes[0].Kind != "proxy" {
		t.Errorf("status = %+v", info)
	}
	// Restore puts every service back to its baseline.
	if err := e.RestoreProxy("m"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if sp.services[0].Web.Enabled || sp.services[1].Web.Enabled {
		t.Errorf("restore left a proxy on: %+v %+v", sp.services[0].Web, sp.services[1].Web)
	}
	// The journal is gone, and a second restore is a clean no-op.
	if err := e.RestoreProxy("m"); err != nil {
		t.Errorf("second restore: %v", err)
	}
}

func TestApplyWithoutLease(t *testing.T) {
	e := NewSystemEffects(newFakeSP(), t.TempDir())
	if err := e.ApplyProxy("m", proxySpec); !errors.Is(err, errNoScope) {
		t.Errorf("apply without a lease: %v", err)
	}
}

func TestApplyUnsupported(t *testing.T) {
	sp := newFakeSP()
	sp.supported = false
	e := NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	if err := e.ApplyProxy("m", proxySpec); !errors.Is(err, systemproxy.ErrUnsupported) {
		t.Errorf("apply on an unsupported machine: %v", err)
	}
}

func TestApplyFailureRollsBack(t *testing.T) {
	sp := newFakeSP()
	sp.failApply = map[string]error{"Ethernet": errors.New("adapter refused")}
	e := NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	if err := e.ApplyProxy("m", proxySpec); err == nil {
		t.Fatal("a failing apply returned no error")
	}
	// Wi-Fi was applied then rolled back; Ethernet never changed. Both baseline.
	if sp.services[0].Web.Enabled || sp.services[1].Web.Enabled {
		t.Errorf("a failed apply left a proxy on: %+v %+v", sp.services[0].Web, sp.services[1].Web)
	}
	// Nothing is recorded as applied.
	if info, _ := e.Status(); info.Scopes[0].Applied != "" {
		t.Errorf("a failed apply reported as applied: %+v", info)
	}
}

func TestReleaseRestores(t *testing.T) {
	sp := newFakeSP()
	e := NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	_ = e.ApplyProxy("m", proxySpec)
	if err := e.ReleaseScope("m"); err != nil {
		t.Fatal(err)
	}
	if sp.services[0].Web.Enabled {
		t.Errorf("release left a proxy on: %+v", sp.services[0].Web)
	}
	if info, _ := e.Status(); len(info.Scopes) != 0 {
		t.Errorf("release left the scope leased: %+v", info)
	}
}

func TestRecoverAfterCrash(t *testing.T) {
	dir := t.TempDir()
	sp := newFakeSP()
	// One effects instance applies and then "crashes" — it never restores.
	crashed := NewSystemEffects(sp, dir)
	_ = crashed.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	if err := crashed.ApplyProxy("m", proxySpec); err != nil {
		t.Fatal(err)
	}
	if !sp.services[0].Web.Enabled {
		t.Fatal("apply did not take")
	}
	// A fresh instance over the same state recovers the orphaned journal.
	fresh := NewSystemEffects(sp, dir)
	if _, err := fresh.Recover(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if sp.services[0].Web.Enabled || sp.services[1].Web.Enabled {
		t.Errorf("recover did not put the machine back: %+v %+v", sp.services[0].Web, sp.services[1].Web)
	}
}

func TestTUNRefused(t *testing.T) {
	e := NewSystemEffects(newFakeSP(), t.TempDir())
	if _, err := e.StartTUN("m", "s", privileged.TUNSpec{}); !errors.Is(err, privileged.ErrUnsupported) {
		t.Errorf("StartTUN: %v", err)
	}
	if _, err := e.TUNState(); !errors.Is(err, privileged.ErrUnsupported) {
		t.Errorf("TUNState: %v", err)
	}
	if _, err := e.WatchTUN(0, time.Now()); !errors.Is(err, privileged.ErrUnsupported) {
		t.Errorf("WatchTUN: %v", err)
	}
	if err := e.StopTUN("m"); !errors.Is(err, privileged.ErrUnsupported) {
		t.Errorf("StopTUN: %v", err)
	}
}

// End to end: the broker protocol over a pipe, driving the real effects.
func TestThroughProtocol(t *testing.T) {
	sp := newFakeSP()
	e := NewSystemEffects(sp, t.TempDir())
	cConn, sConn := net.Pipe()
	go privileged.NewBroker(e).Serve(sConn)
	t.Cleanup(func() { cConn.Close(); sConn.Close() })
	cl := privileged.NewClient(cConn)

	if err := cl.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"}); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := cl.ApplyProxy("m", proxySpec); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !sp.services[0].Web.Enabled {
		t.Error("apply through the protocol did not reach the machine")
	}
	info, err := cl.Status()
	if err != nil || len(info.Scopes) != 1 || info.Scopes[0].Applied != "proxy" {
		t.Errorf("status through the protocol = %+v (%v)", info, err)
	}
	// A valid TUN spec passes the broker's validation and reaches the effect,
	// which refuses it with the unsupported code, all the way to the client.
	validTUN := privileged.TUNSpec{Inet4: "172.19.0.1/30",
		MTU: 9000, Stack: "system", IPv6Policy: "proxy", LANPolicy: "respect-rules", DNS: "1.1.1.1",
		Upstream: privileged.Upstream{Port: 41080, User: strings.Repeat("u", 32), Pass: strings.Repeat("p", 32)}}
	var perr *privileged.Error
	cl.SetSession("s-1")
	if _, err := cl.StartTUN("m", validTUN); !errors.As(err, &perr) || perr.Code != privileged.CodeUnsupported {
		t.Errorf("tun through the protocol: %v", err)
	}
	if err := cl.RestoreProxy("m"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if sp.services[0].Web.Enabled {
		t.Error("restore through the protocol did not reach the machine")
	}
}

func TestNilBackendAndReAcquire(t *testing.T) {
	// A nil backend falls back to the real one; Status is in-memory, so it works
	// without touching a machine.
	e := NewSystemEffects(nil, t.TempDir())
	if info, err := e.Status(); err != nil || len(info.Scopes) != 0 {
		t.Errorf("nil-backend status = %+v (%v)", info, err)
	}
	// Re-acquiring a scope is idempotent and updates its kind.
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "tun"})
	info, _ := e.Status()
	if len(info.Scopes) != 1 || info.Scopes[0].Kind != "tun" {
		t.Errorf("re-acquire = %+v", info)
	}
}

func TestApplyNoServices(t *testing.T) {
	sp := newFakeSP()
	sp.services = nil
	e := NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	if err := e.ApplyProxy("m", proxySpec); !errors.Is(err, systemproxy.ErrUnsupported) {
		t.Errorf("apply with no services: %v", err)
	}
}

func TestRestoreConflictPaths(t *testing.T) {
	// Changed by something else: after apply, a service is moved to a third value;
	// restore leaves it (a conflict) and returns cleanly.
	sp := newFakeSP()
	e := NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	_ = e.ApplyProxy("m", proxySpec)
	sp.services[0].Web = systemproxy.Proxy{Server: "10.0.0.9", Port: 3128, Enabled: true}
	if err := e.RestoreProxy("m"); err != nil {
		t.Errorf("restore over a conflict errored: %v", err)
	}
	if sp.services[0].Web.Server != "10.0.0.9" {
		t.Errorf("restore overwrote a foreign change: %+v", sp.services[0].Web)
	}

	// Already at baseline: a service put back by hand needs no restore write.
	sp = newFakeSP()
	e = NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	_ = e.ApplyProxy("m", proxySpec)
	sp.services[0].Web, sp.services[0].SecureWeb = systemproxy.Proxy{}, systemproxy.Proxy{}
	sp.services[1].Web, sp.services[1].SecureWeb = systemproxy.Proxy{}, systemproxy.Proxy{}
	if err := e.RestoreProxy("m"); err != nil {
		t.Errorf("restore of an already-baseline machine: %v", err)
	}

	// Read error during restore: the step is a conflict, not a crash.
	sp = newFakeSP()
	e = NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	_ = e.ApplyProxy("m", proxySpec)
	sp.failRead = map[string]error{"Wi-Fi": errors.New("read refused")}
	if err := e.RestoreProxy("m"); err != nil {
		t.Errorf("restore over a read error errored: %v", err)
	}
}

func TestRecoverBrokenJournal(t *testing.T) {
	dir := t.TempDir()
	sp := newFakeSP()
	// One journal that can be read and needs restoring, beside one that cannot.
	crashed := NewSystemEffects(sp, dir)
	_ = crashed.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	if err := crashed.ApplyProxy("m", proxySpec); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "journal", "bad.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := NewSystemEffects(sp, dir).Recover()
	if err != nil {
		t.Fatalf("a corrupt journal failed the whole recovery: %v", err)
	}
	if rep.Unreadable != 1 {
		t.Errorf("a corrupt journal was not counted: %+v", rep)
	}
	if rep.Transactions != 1 || len(rep.Restored) != 2 {
		t.Errorf("the readable journal was not reported: %+v", rep)
	}
	// The unreadable one does not hold the readable one's machine hostage.
	if sp.services[0].Web.Enabled || sp.services[1].Web.Enabled {
		t.Errorf("a corrupt journal stopped the rest being restored: %+v %+v", sp.services[0].Web, sp.services[1].Web)
	}
}

func TestApplyJournalCreateError(t *testing.T) {
	// A state path that is a file, not a directory, makes the journal write fail;
	// apply surfaces it rather than pressing on without a record.
	bad := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(bad, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := NewSystemEffects(newFakeSP(), bad)
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	if err := e.ApplyProxy("m", proxySpec); err == nil {
		t.Error("apply with an unwritable journal returned no error")
	}
}

func TestApplyBaselineError(t *testing.T) {
	sp := newFakeSP()
	sp.failBaseline = errors.New("cannot read baseline")
	e := NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	if err := e.ApplyProxy("m", proxySpec); err == nil {
		t.Error("a baseline-read failure did not surface")
	}
}

func TestRecoverListError(t *testing.T) {
	// A state dir whose "journal" is a file, not a directory, makes List fail.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "journal"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSystemEffects(newFakeSP(), dir).Recover(); err == nil {
		t.Error("a broken journal directory did not surface from Recover")
	}
}

// TestApplyVerifyMismatchRollsBack: when the backend's Desired renames a service,
// the journal has no step under the new name, so Verify fails and apply rolls
// back what it changed rather than leaving a half-pointed machine.
func TestApplyVerifyMismatchRollsBack(t *testing.T) {
	sp := newFakeSP()
	sp.rename = true
	e := NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	if err := e.ApplyProxy("m", proxySpec); err == nil {
		t.Fatal("a verify mismatch returned no error")
	}
	if sp.services[0].Web.Enabled || sp.services[1].Web.Enabled {
		t.Errorf("a failed verify left a proxy on: %+v %+v", sp.services[0].Web, sp.services[1].Web)
	}
	if info, _ := e.Status(); info.Scopes[0].Applied != "" {
		t.Errorf("a failed verify reported as applied: %+v", info)
	}
}

// TestRestoreServiceFailureIsConflict: a restore write that fails is left as a
// conflict, and RestoreProxy still returns cleanly.
func TestRestoreServiceFailureIsConflict(t *testing.T) {
	sp := newFakeSP()
	e := NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	_ = e.ApplyProxy("m", proxySpec)
	sp.failRestore = map[string]error{"Wi-Fi": errors.New("restore refused")}
	if err := e.RestoreProxy("m"); err != nil {
		t.Errorf("restore over a write failure errored: %v", err)
	}
	// The service the restore could not write is left as it was applied.
	if !sp.services[0].Web.Enabled {
		t.Errorf("a failed restore changed the service anyway: %+v", sp.services[0].Web)
	}
}

// TestReconcileBaselineEqualsApplied: a step whose Before equals its After, with
// the live service equal to both, is rolled back with no write — a concurrent
// edit is not overwritten and a setter failure is no conflict.
func TestReconcileBaselineEqualsApplied(t *testing.T) {
	sp := newFakeSP()
	sp.failRestore = map[string]error{"Wi-Fi": errors.New("a write was attempted")}
	j, err := journal.Create(t.TempDir(), "same", "t", "s", journal.Owner{}, 1, "d")
	if err != nil {
		t.Fatal(err)
	}
	same := sp.services[0]
	if err := j.Intend(same, same); err != nil {
		t.Fatal(err)
	}
	var rep privileged.RecoveryReport
	reconcile(context.Background(), sp, j, &rep)
	if j.Steps[0].Phase != journal.RolledBack || len(rep.Conflicts) != 0 || len(rep.Restored) != 1 {
		t.Errorf("phase %s, report %+v; want rolled back with no write", j.Steps[0].Phase, rep)
	}
}

// TestRecoverSkipsFinishedAndRolledBack: Recover leaves a terminal journal alone
// and, on an unfinished one, reconcile skips a step already rolled back.
func TestRecoverSkipsFinishedAndRolledBack(t *testing.T) {
	dir := t.TempDir()
	sp := newFakeSP()
	owner := journal.Owner{PID: os.Getpid(), StartedAt: 1, UID: os.Getuid()}

	// A journal created but never intended is terminal (nothing to undo); Recover
	// skips it.
	if _, err := journal.Create(dir, "empty", "t", "s", owner, 1, "d"); err != nil {
		t.Fatal(err)
	}
	// A journal with one verified step and one rolled-back step: reconcile acts on
	// the first and skips the second.
	j, err := journal.Create(dir, "mixed", "t", "s", owner, 1, "d")
	if err != nil {
		t.Fatal(err)
	}
	a := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi"}
	aOn := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi", Web: systemproxy.Proxy{Server: "127.0.0.1", Port: 1, Enabled: true}}
	b := systemproxy.Service{Name: "Ethernet", ID: "Ethernet"}
	bOn := systemproxy.Service{Name: "Ethernet", ID: "Ethernet", Web: systemproxy.Proxy{Server: "127.0.0.1", Port: 1, Enabled: true}}
	j.Intend(a, aOn)
	j.Verify("Wi-Fi", aOn)
	j.Intend(b, bOn)
	j.Verify("Ethernet", bOn)
	j.Rollback("Ethernet")

	if _, err := NewSystemEffects(sp, dir).Recover(); err != nil {
		t.Fatalf("recover: %v", err)
	}
}

// Settings that belong to a login session are refused, not driven. A service
// running as root would set its own session's and report success, leaving the
// user's untouched — a worse outcome than refusing.
func TestApplyRefusesPerUserSettings(t *testing.T) {
	sp := newFakeSP()
	sp.perUser = true
	e := NewSystemEffects(sp, t.TempDir())
	_ = e.AcquireScope("m", privileged.ScopeSpec{Kind: "proxy"})
	err := e.ApplyProxy("m", proxySpec)
	if !errors.Is(err, systemproxy.ErrUnsupported) {
		t.Fatalf("a per-user backend: %v", err)
	}
	if !strings.Contains(err.Error(), "login session") {
		t.Errorf("the refusal does not say why: %v", err)
	}
	// Nothing was touched and nothing was journalled.
	if sp.services[0].Web.Enabled || sp.services[1].Web.Enabled {
		t.Errorf("a refused apply changed the machine: %+v", sp.services[0].Web)
	}
	if info, _ := e.Status(); info.Scopes[0].Applied != "" {
		t.Errorf("a refused apply reported as applied: %+v", info)
	}
}
