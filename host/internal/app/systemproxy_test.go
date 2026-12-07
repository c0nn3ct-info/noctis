package app

import (
	"context"
	"errors"
	"os"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/journal"
	"noctis/internal/systemproxy"
)

// fakeProxy is an in-memory mode-2 backend: two services, whose state it holds
// and mutates, so the app orchestration is exercised without networksetup.
type fakeProxy struct {
	mu          sync.Mutex
	supported   bool
	reason      string
	svc         map[string]*systemproxy.Service
	order       []string
	applyErrOn  string // a service name whose ApplyService fails
	readErrOn   string
	baselineErr bool
	rename      bool // Desired renames each service, so Verify finds no step
}

func newFakeProxy() *fakeProxy {
	f := &fakeProxy{supported: true, svc: map[string]*systemproxy.Service{}}
	for _, name := range []string{"Wi-Fi", "USB LAN"} {
		f.order = append(f.order, name)
		f.svc[name] = &systemproxy.Service{Name: name, ID: name, Bypass: []string{"*.local"}}
	}
	return f
}

func (f *fakeProxy) Capabilities(context.Context) systemproxy.Capabilities {
	return systemproxy.Capabilities{Supported: f.supported, Reason: f.reason, Backend: "fake", Scope: "services"}
}

func (f *fakeProxy) ReadBaseline(context.Context) (*systemproxy.Baseline, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.supported {
		return nil, systemproxy.ErrUnsupported
	}
	if f.baselineErr {
		return nil, errors.New("baseline read refused")
	}
	b := &systemproxy.Baseline{}
	for _, name := range f.order {
		b.Services = append(b.Services, *f.svc[name])
	}
	return b, nil
}

func (f *fakeProxy) Desired(baseline *systemproxy.Baseline, intent systemproxy.Intent) []systemproxy.Service {
	var out []systemproxy.Service
	for _, s := range baseline.Services {
		n := s
		p := systemproxy.Proxy{Server: intent.HTTPHost, Port: intent.HTTPPort, Enabled: true}
		n.Web, n.SecureWeb = p, p
		if f.rename {
			n.Name += "-renamed"
		}
		out = append(out, n)
	}
	return out
}

func (f *fakeProxy) ApplyService(_ context.Context, want systemproxy.Service) (systemproxy.Service, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if want.Name == f.applyErrOn {
		return systemproxy.Service{}, errors.New("apply refused")
	}
	cur := f.svc[want.Name]
	if cur == nil { // a renamed service the baseline never held
		return want, nil
	}
	cur.Web, cur.SecureWeb = want.Web, want.SecureWeb
	return *cur, nil
}

func (f *fakeProxy) ReadService(_ context.Context, name string) (systemproxy.Service, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == f.readErrOn {
		return systemproxy.Service{}, errors.New("read refused")
	}
	return *f.svc[name], nil
}

func (f *fakeProxy) RestoreService(_ context.Context, want systemproxy.Service) (systemproxy.Service, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*f.svc[want.Name] = want
	return want, nil
}

func (f *fakeProxy) applied(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.svc[name].Web.Enabled
}

func TestProxyStatus(t *testing.T) {
	a := testApp(t)
	f := newFakeProxy()
	a.SystemProxy = f
	st, err := a.ProxyStatus(context.Background(), nil)
	if err != nil || !st.Capabilities.Supported || len(st.Baseline.Services) != 2 || st.Preview != nil {
		t.Fatalf("status = %+v %v", st, err)
	}
	st, _ = a.ProxyStatus(context.Background(), &systemproxy.Intent{HTTPHost: "127.0.0.1", HTTPPort: 3128})
	if len(st.Preview) != 2 || st.Preview[0].Web.Port != 3128 {
		t.Errorf("preview = %+v", st.Preview)
	}
	// Unsupported: capabilities only, no baseline, no error.
	f.supported, f.reason = false, "nope"
	st, err = a.ProxyStatus(context.Background(), nil)
	if err != nil || st.Capabilities.Supported || st.Baseline != nil {
		t.Errorf("unsupported: %+v %v", st, err)
	}
	// A read that fails is an error.
	f.supported = true
	f.baselineErr = true
	if _, err := a.ProxyStatus(context.Background(), nil); err == nil {
		t.Error("read failure not surfaced")
	}
}

func TestUpMode2ApplyAndRestore(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	f := newFakeProxy()
	a.SystemProxy = f
	r, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt", SystemMode: 2})
	if err != nil {
		t.Fatalf("up mode 2: %v", err)
	}
	if !r.SystemProxied() {
		t.Error("session is not system-proxied")
	}
	// Both services now point at the session's http listener.
	port := r.Endpoints[0].Port
	for _, name := range []string{"Wi-Fi", "USB LAN"} {
		if !f.applied(name) || f.svc[name].Web.Port != port {
			t.Errorf("%s not applied: %+v", name, f.svc[name].Web)
		}
	}
	// The registry says mode 2, and a journal exists while it runs.
	l, _ := a.Status()
	if len(l.Entries) != 1 || l.Entries[0].Record.Mode != 2 {
		t.Errorf("record mode = %+v", l.Entries)
	}
	journals, _, _ := journal.List(a.Dirs.State)
	if len(journals) != 1 || journals[0].Phase != journal.Applied {
		t.Fatalf("journal = %+v", journals)
	}
	// Stop puts the machine back and removes the journal.
	r.Stop(context.Background())
	for _, name := range []string{"Wi-Fi", "USB LAN"} {
		if f.applied(name) {
			t.Errorf("%s still applied after stop", name)
		}
	}
	journals, _, _ = journal.List(a.Dirs.State)
	if len(journals) != 0 {
		t.Errorf("journal survived a clean stop: %+v", journals)
	}
}

func TestUpMode2Failures(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	// An unsupported machine fails the mode-2 up, and no session is left.
	f := newFakeProxy()
	f.supported, f.reason = false, "no networksetup"
	a.SystemProxy = f
	if _, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt", SystemMode: 2}); !errors.Is(err, systemproxy.ErrUnsupported) {
		t.Errorf("unsupported: %v", err)
	}
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("a failed mode-2 up left a record: %+v", l.Entries)
	}
	// Apply that fails on the second service rolls back the first.
	f = newFakeProxy()
	f.applyErrOn = "USB LAN"
	a.SystemProxy = f
	if _, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt", SystemMode: 2}); err == nil || !strings.Contains(err.Error(), "USB LAN") {
		t.Errorf("apply failure: %v", err)
	}
	if f.applied("Wi-Fi") {
		t.Error("the first service was not rolled back after the second failed")
	}
	if journals, _, _ := journal.List(a.Dirs.State); len(journals) != 0 {
		t.Errorf("a rolled-back apply left a journal: %+v", journals)
	}
	// No services in scope.
	f = newFakeProxy()
	f.order, f.svc = nil, map[string]*systemproxy.Service{}
	a.SystemProxy = f
	if _, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt", SystemMode: 2}); !errors.Is(err, systemproxy.ErrUnsupported) {
		t.Errorf("no services: %v", err)
	}
}

func TestRecover(t *testing.T) {
	a := testApp(t)
	f := newFakeProxy()
	a.SystemProxy = f
	// Nothing to recover.
	if out, err := a.Recover(context.Background(), "", false); err != nil || len(out) != 0 {
		t.Fatalf("empty: %+v %v", out, err)
	}
	// Forge a stuck journal from a dead owner: Wi-Fi applied, still on the
	// machine; the owner PID is gone.
	f.svc["Wi-Fi"].Web = systemproxy.Proxy{Server: "127.0.0.1", Port: 3128, Enabled: true}
	f.svc["Wi-Fi"].SecureWeb = f.svc["Wi-Fi"].Web
	owner := journal.Owner{PID: 9999999, StartedAt: 1, UID: os.Getuid()}
	j, err := journal.Create(a.Dirs.State, "dead-1", "t", "services", owner, 1, "d")
	if err != nil {
		t.Fatal(err)
	}
	before := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi", Bypass: []string{"*.local"}}
	after := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi", Web: f.svc["Wi-Fi"].Web, SecureWeb: f.svc["Wi-Fi"].Web}
	j.Intend(before, after)
	j.Verify("Wi-Fi", after)
	// Preview first: says what it would do, changes nothing.
	out, err := a.Recover(context.Background(), "", true)
	if err != nil || len(out) != 1 || out[0].Outcome != "preview" || out[0].Restored[0] != "Wi-Fi" {
		t.Fatalf("preview: %+v %v", out, err)
	}
	if !f.applied("Wi-Fi") {
		t.Error("preview changed the machine")
	}
	// Recover for real: the setting goes back, the journal is gone.
	out, err = a.Recover(context.Background(), "dead", false)
	if err != nil || len(out) != 1 || out[0].Outcome != "restored" || out[0].Restored[0] != "Wi-Fi" {
		t.Fatalf("recover: %+v %v", out, err)
	}
	if f.applied("Wi-Fi") {
		t.Error("Wi-Fi was not restored")
	}
	if journals, _, _ := journal.List(a.Dirs.State); len(journals) != 0 {
		t.Errorf("journal left after recovery: %+v", journals)
	}
}

func TestRecoverSkipsLiveOwnerAndHandlesConflicts(t *testing.T) {
	a := testApp(t)
	f := newFakeProxy()
	a.SystemProxy = f
	// A live owner is skipped.
	live := journal.Owner{PID: os.Getpid(), StartedAt: time.Now().Unix(), UID: os.Getuid()}
	j, _ := journal.Create(a.Dirs.State, "live-1", "t", "s", live, 1, "d")
	before := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi"}
	after := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi", Web: systemproxy.Proxy{Server: "127.0.0.1", Port: 1, Enabled: true}}
	j.Intend(before, after)
	j.Verify("Wi-Fi", after)
	out, _ := a.Recover(context.Background(), "", false)
	if len(out) != 1 || out[0].Outcome != "skipped" {
		t.Fatalf("live owner: %+v", out)
	}
	// A dead owner whose Wi-Fi was changed by someone else: conflict, left.
	dead := journal.Owner{PID: 9999999, StartedAt: 1, UID: os.Getuid()}
	j2, _ := journal.Create(a.Dirs.State, "conf-1", "t", "s", dead, 1, "d")
	j2.Intend(before, after)
	j2.Verify("Wi-Fi", after)
	f.svc["Wi-Fi"].Web = systemproxy.Proxy{Server: "10.0.0.9", Port: 9, Enabled: true} // a third party
	out, _ = a.Recover(context.Background(), "conf", false)
	if len(out) != 1 || out[0].Outcome != "conflicted" || out[0].Conflicts[0] != "Wi-Fi" {
		t.Fatalf("conflict: %+v", out)
	}
	if f.svc["Wi-Fi"].Web.Server != "10.0.0.9" {
		t.Error("a conflicting value was overwritten")
	}
	// A dead owner whose setting was already put back: restored, no write.
	j3, _ := journal.Create(a.Dirs.State, "back-1", "t", "s", dead, 1, "d")
	j3.Intend(before, after)
	j3.Verify("Wi-Fi", after)
	f.svc["Wi-Fi"].Web = systemproxy.Proxy{} // baseline
	f.svc["Wi-Fi"].SecureWeb = systemproxy.Proxy{}
	out, _ = a.Recover(context.Background(), "back", false)
	if len(out) != 1 || out[0].Outcome != "restored" {
		t.Fatalf("already back: %+v", out)
	}
	// A read failure during recovery is a conflict, not a crash.
	j4, _ := journal.Create(a.Dirs.State, "readerr-1", "t", "s", dead, 1, "d")
	j4.Intend(before, after)
	j4.Verify("Wi-Fi", after)
	f.readErrOn = "Wi-Fi"
	out, _ = a.Recover(context.Background(), "readerr", false)
	if len(out) != 1 || out[0].Outcome != "conflicted" {
		t.Fatalf("read error: %+v", out)
	}
	f.readErrOn = ""
}

func TestRecoverBrokenJournal(t *testing.T) {
	a := testApp(t)
	a.SystemProxy = newFakeProxy()
	dir := a.Dirs.State + "/journal"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/junk.json", []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := a.Recover(context.Background(), "", false)
	if err != nil || len(out) != 1 || out[0].Outcome != "failed" || !strings.Contains(out[0].Reason, "corrupt") {
		t.Fatalf("broken: %+v %v", out, err)
	}
	// A state dir that cannot be listed is an error.
	broken := testApp(t)
	broken.SystemProxy = newFakeProxy()
	if err := os.WriteFile(broken.Dirs.State+"/journal", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := broken.Recover(context.Background(), "", false); err == nil {
		t.Error("a file-journal listed fine")
	}
}

// A restore that cannot write is a conflict, so recovery keeps going.
func TestRecoverRestoreFailure(t *testing.T) {
	a := testApp(t)
	f := &restoreFailProxy{fakeProxy: newFakeProxy()}
	a.SystemProxy = f
	f.svc["Wi-Fi"].Web = systemproxy.Proxy{Server: "127.0.0.1", Port: 3128, Enabled: true}
	f.svc["Wi-Fi"].SecureWeb = f.svc["Wi-Fi"].Web
	dead := journal.Owner{PID: 9999999, StartedAt: 1, UID: os.Getuid()}
	j, _ := journal.Create(a.Dirs.State, "rf-1", "t", "s", dead, 1, "d")
	before := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi"}
	after := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi", Web: f.svc["Wi-Fi"].Web, SecureWeb: f.svc["Wi-Fi"].Web}
	j.Intend(before, after)
	j.Verify("Wi-Fi", after)
	out, _ := a.Recover(context.Background(), "rf", false)
	if len(out) != 1 || out[0].Outcome != "conflicted" || len(out[0].Conflicts) != 1 {
		t.Fatalf("restore failure: %+v", out)
	}
}

type restoreFailProxy struct{ *fakeProxy }

func (r *restoreFailProxy) RestoreService(context.Context, systemproxy.Service) (systemproxy.Service, error) {
	return systemproxy.Service{}, errors.New("restore refused")
}

// splitHostPort is exercised through Up; a direct check covers the odd input.
func TestSplitHostPort(t *testing.T) {
	if h, p := splitHostPort("127.0.0.1:8080"); h != "127.0.0.1" || p != 8080 {
		t.Errorf("got %s %d", h, p)
	}
	if h, p := splitHostPort("garbage"); h != "garbage" || p != 0 {
		t.Errorf("odd = %s %d", h, p)
	}
}

var _ = strconv.Atoi

// With no backend injected, the app uses the real machine's. Read-only, and
// only where networksetup exists.
func TestProxyBackendDefaultsToTheMachine(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the default backend is macOS here")
	}
	a := testApp(t)
	st, err := a.ProxyStatus(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Capabilities.Backend != "networksetup" {
		t.Errorf("backend = %q", st.Capabilities.Backend)
	}
}

// A journal that cannot be created fails the mode-2 apply before any change.
func TestApplySystemJournalFailure(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	f := newFakeProxy()
	a.SystemProxy = f
	// State root is a file: journal.Create cannot make its directory.
	if err := os.Remove(a.Dirs.State); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.Dirs.State, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt", SystemMode: 2}); err == nil {
		t.Error("a mode-2 up with an unwritable journal succeeded")
	}
	if f.applied("Wi-Fi") {
		t.Error("the machine was changed despite the journal failure")
	}
}

// TestUpMode2BaselineError: a baseline read that fails aborts the mode-2 up
// before any mutation, leaving no session and no journal.
func TestUpMode2BaselineError(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	f := newFakeProxy()
	f.baselineErr = true
	a.SystemProxy = f
	if _, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt", SystemMode: 2}); err == nil {
		t.Error("a baseline-read failure did not fail the up")
	}
	if journals, _, _ := journal.List(a.Dirs.State); len(journals) != 0 {
		t.Errorf("a failed baseline read left a journal: %+v", journals)
	}
}

// TestUpMode2VerifyMismatch: when Desired renames a service the journal has no
// step under the new name, so Verify fails and the up rolls back and errors.
func TestUpMode2VerifyMismatch(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	f := newFakeProxy()
	f.rename = true
	a.SystemProxy = f
	if _, err := a.Up(context.Background(), UpInput{Ref: "Frankfurt", SystemMode: 2}); err == nil {
		t.Error("a verify mismatch did not fail the up")
	}
	if f.applied("Wi-Fi") {
		t.Error("the first service was not rolled back after a verify mismatch")
	}
	if journals, _, _ := journal.List(a.Dirs.State); len(journals) != 0 {
		t.Errorf("a rolled-back up left a journal: %+v", journals)
	}
}

// TestRecoverSkipsFinishedAndRolledBack: Recover leaves a terminal journal alone
// and, on an unfinished one, reconcile skips a step already rolled back.
func TestRecoverSkipsFinishedAndRolledBack(t *testing.T) {
	a := testApp(t)
	f := newFakeProxy()
	a.SystemProxy = f
	dead := journal.Owner{PID: 9999999, StartedAt: 1, UID: os.Getuid()}

	// Created but never intended: terminal, nothing to undo. Recover skips it.
	if _, err := journal.Create(a.Dirs.State, "empty-1", "t", "s", dead, 1, "d"); err != nil {
		t.Fatal(err)
	}
	// One verified step and one rolled-back step: reconcile acts on the first and
	// skips the second.
	j, err := journal.Create(a.Dirs.State, "mixed-1", "t", "s", dead, 1, "d")
	if err != nil {
		t.Fatal(err)
	}
	wifi := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi"}
	wifiOn := systemproxy.Service{Name: "Wi-Fi", ID: "Wi-Fi", Web: systemproxy.Proxy{Server: "127.0.0.1", Port: 1, Enabled: true}}
	usb := systemproxy.Service{Name: "USB LAN", ID: "USB LAN"}
	usbOn := systemproxy.Service{Name: "USB LAN", ID: "USB LAN", Web: systemproxy.Proxy{Server: "127.0.0.1", Port: 1, Enabled: true}}
	j.Intend(wifi, wifiOn)
	j.Verify("Wi-Fi", wifiOn)
	j.Intend(usb, usbOn)
	j.Verify("USB LAN", usbOn)
	j.Rollback("USB LAN")

	out, err := a.Recover(context.Background(), "", false)
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	// Only the mixed journal is acted on; the empty one is skipped silently.
	if len(out) != 1 || out[0].SessionID != "mixed-1" {
		t.Fatalf("recover results = %+v", out)
	}
}

func TestReconcileProxyEndpoints(t *testing.T) {
	endpoint := systemproxy.Proxy{Server: "127.0.0.1", Port: 3128, Enabled: true}
	before := systemproxy.Service{Name: "Wi-Fi", Web: endpoint, SecureWeb: endpoint, PACEnabled: true, PACURL: "http://proxy/pac", AutoDiscovery: true, Native: "baseline"}
	after := systemproxy.Service{Name: "Wi-Fi", Web: endpoint, SecureWeb: endpoint, Bypass: []string{"<local>"}}
	edited := after
	edited.Bypass = []string{"user.example"}
	different := before
	different.Web.Port++
	for _, tc := range []struct {
		name              string
		baseline, current systemproxy.Service
		phase             journal.StepPhase
		write             bool
	}{
		{"applied", before, after, journal.RolledBack, true},
		{"already restored", before, before, journal.RolledBack, false},
		{"user edit", before, edited, journal.StepConflict, false},
		{"changed endpoint with bypass edit", different, edited, journal.RolledBack, true},
		// A step whose baseline equals what it applied is already restored: no write.
		{"baseline equals applied", after, after, journal.RolledBack, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, err := journal.Create(t.TempDir(), "session", "tx", "scope", journal.Owner{}, 1, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := j.Intend(tc.baseline, after); err != nil {
				t.Fatal(err)
			}
			current := tc.current
			// A distinct encoding also makes an unnecessary write observable.
			current.Native = "read-back"
			f := newFakeProxy()
			f.svc[current.Name] = &current
			reconcile(context.Background(), f, j, nil)
			want := tc.current
			want.Native = "read-back"
			if tc.write {
				want = tc.baseline
			}
			if j.Steps[0].Phase != tc.phase || !reflect.DeepEqual(current, want) {
				t.Errorf("phase %s, service %+v; want %s, %+v", j.Steps[0].Phase, current, tc.phase, want)
			}
		})
	}
}
