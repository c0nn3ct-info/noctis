package journal

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"noctis/internal/systemproxy"
	"noctis/internal/testcore"
)

func svc(name string, port int) systemproxy.Service {
	return systemproxy.Service{Name: name, ID: name, Web: systemproxy.Proxy{Server: "127.0.0.1", Port: port, Enabled: true}}
}

func owner() Owner { return Owner{PID: os.Getpid(), StartedAt: 1, UID: os.Getuid()} }

func create(t *testing.T) (*Journal, string) {
	t.Helper()
	state := t.TempDir()
	j, err := Create(state, "sess-1", "txn-1", "network services", owner(), 1, "digest-abc")
	if err != nil {
		t.Fatal(err)
	}
	return j, state
}

func TestWriteAheadOrder(t *testing.T) {
	j, _ := create(t)
	// Prepared, on disk, private, before any mutation.
	if j.Phase != Prepared {
		t.Fatalf("phase = %s", j.Phase)
	}
	if p := testcore.OwnerOnly(j.Path()); p != "" {
		t.Fatalf("file: %s", p)
	}
	before := svc("Wi-Fi", 8080)
	after := svc("Wi-Fi", 3128)
	if err := j.Intend(before, after); err != nil {
		t.Fatal(err)
	}
	// After Intend the phase is Applying and the step is intended, on disk.
	reloaded, err := Load(j.Path())
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Phase != Applying || len(reloaded.Steps) != 1 || reloaded.Steps[0].Phase != Intended {
		t.Fatalf("after intend: %+v", reloaded)
	}
	if reloaded.Steps[0].Before.Web.Port != 8080 || reloaded.Steps[0].After.Web.Port != 3128 {
		t.Errorf("step = %+v", reloaded.Steps[0])
	}
	if err := j.Verify("Wi-Fi", after); err != nil {
		t.Fatal(err)
	}
	if j.Phase != Applied {
		t.Errorf("phase after the only verify = %s", j.Phase)
	}
	// Verify of a service never intended is an error.
	if err := j.Verify("Nope", after); err == nil {
		t.Error("verify of an unknown service succeeded")
	}
}

func TestApplyRestoreLifecycle(t *testing.T) {
	j, state := create(t)
	for _, name := range []string{"Wi-Fi", "USB LAN"} {
		if err := j.Intend(svc(name, 8080), svc(name, 3128)); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Verify("Wi-Fi", svc("Wi-Fi", 3128)); err != nil {
		t.Fatal(err)
	}
	// Not all verified yet.
	if j.Phase == Applied {
		t.Error("Applied before every step verified")
	}
	if err := j.Verify("USB LAN", svc("USB LAN", 3128)); err != nil {
		t.Fatal(err)
	}
	if j.Phase != Applied {
		t.Errorf("phase = %s", j.Phase)
	}
	if !j.Unfinished() {
		t.Error("an applied transaction is unfinished until restored")
	}
	// Restore: one key put back, one changed by someone else.
	if err := j.BeginRestore(); err != nil {
		t.Fatal(err)
	}
	if j.Phase != Restoring {
		t.Errorf("phase = %s", j.Phase)
	}
	if err := j.Rollback("Wi-Fi"); err != nil {
		t.Fatal(err)
	}
	if err := j.Conflict("USB LAN", "changed by the user"); err != nil {
		t.Fatal(err)
	}
	// One key back, one left to the user's change: Conflicted, not clean,
	// but nothing of ours is left, so it is removable and finished.
	if err := j.Finish(); err != nil {
		t.Fatal(err)
	}
	if j.Phase != Conflicted || j.Unfinished() {
		t.Errorf("phase = %s unfinished=%v", j.Phase, j.Unfinished())
	}
	if err := j.Remove(); err != nil {
		t.Errorf("a conflicted journal was not removable: %v", err)
	}
	_ = state

	// A step of ours left applied is Failed and kept.
	jf, _ := Create(state, "sess-f", "txn-f", "x", owner(), 1, "d")
	jf.Intend(svc("Wi-Fi", 8080), svc("Wi-Fi", 3128))
	jf.Verify("Wi-Fi", svc("Wi-Fi", 3128))
	jf.BeginRestore()
	if err := jf.Finish(); err != nil {
		t.Fatal(err)
	}
	if jf.Phase != Failed || !jf.Unfinished() {
		t.Errorf("failed phase = %s unfinished=%v", jf.Phase, jf.Unfinished())
	}
	if err := jf.Remove(); err == nil {
		t.Error("a failed journal was removed")
	}
	if _, err := os.Stat(jf.Path()); err != nil {
		t.Error("the failed journal is gone")
	}

	// A clean run: every step rolled back, Restored, removable.
	j2, _ := Create(state, "sess-2", "txn-2", "x", owner(), 1, "d")
	if err := j2.Intend(svc("Wi-Fi", 8080), svc("Wi-Fi", 3128)); err != nil {
		t.Fatal(err)
	}
	j2.Verify("Wi-Fi", svc("Wi-Fi", 3128))
	j2.BeginRestore()
	j2.Rollback("Wi-Fi")
	if err := j2.Finish(); err != nil || j2.Phase != Restored {
		t.Fatalf("finish: %v phase %s", err, j2.Phase)
	}
	if j2.Unfinished() {
		t.Error("a restored transaction is finished")
	}
	if err := j2.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(j2.Path()); !os.IsNotExist(err) {
		t.Error("the restored journal survived Remove")
	}
	// Remove again is fine.
	if err := j2.Remove(); err != nil {
		t.Errorf("second remove: %v", err)
	}
}

func TestMarkAppliedAndConflictOnly(t *testing.T) {
	j, _ := create(t)
	if err := j.MarkApplied(); err != nil {
		t.Fatal(err)
	}
	if j.Phase != Applied {
		t.Errorf("phase = %s", j.Phase)
	}
	// Rollback/Conflict of an unknown service are no-ops, not panics.
	if err := j.Rollback("Nope"); err != nil {
		t.Error(err)
	}
	if err := j.Conflict("Nope", "x"); err != nil {
		t.Error(err)
	}
}

func TestUnfinished(t *testing.T) {
	j, _ := create(t)
	// Prepared with no steps: nothing was written, nothing to undo.
	if j.Unfinished() {
		t.Error("a bare prepared journal is unfinished")
	}
	j.Intend(svc("Wi-Fi", 8080), svc("Wi-Fi", 3128))
	j.Phase = Prepared // pretend a crash right after the first intend synced
	if !j.Unfinished() {
		t.Error("prepared with an intended step is unfinished")
	}
}

func TestLoadAndList(t *testing.T) {
	j, state := create(t)
	j.Intend(svc("Wi-Fi", 8080), svc("Wi-Fi", 3128))
	// A second, finished one, and a broken file.
	j2, _ := Create(state, "sess-2", "txn-2", "x", owner(), 1, "d")
	j2.Phase = Restored
	j2.save()
	dir := filepath.Join(state, "journal")
	if err := os.WriteFile(filepath.Join(dir, "junk.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "future.json"), []byte(`{"version":99,"sessionID":"x","owner":{"pid":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "anon.json"), []byte(`{"version":1,"sessionID":"","owner":{"pid":0}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}
	journals, broken, err := List(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(journals) != 2 || len(broken) != 3 {
		t.Fatalf("journals %d broken %d", len(journals), len(broken))
	}
	for path, e := range broken {
		if !errors.Is(e, ErrCorrupt) && !strings.Contains(e.Error(), "corrupt") {
			t.Errorf("%s: %v", path, e)
		}
	}
	// No journal dir at all: nothing, no error.
	js, br, err := List(t.TempDir())
	if err != nil || js != nil || br != nil {
		t.Errorf("empty state: %v %v %v", js, br, err)
	}
}

func TestLoadErrors(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("missing file loaded")
	}
	dir := t.TempDir()
	big := filepath.Join(dir, "big.json")
	old := MaxSize
	MaxSize = 16
	t.Cleanup(func() { MaxSize = old })
	if err := os.WriteFile(big, []byte(strings.Repeat(" ", 64)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(big); err == nil {
		t.Error("oversized journal loaded")
	}
}

func TestCreateAndSaveFailures(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(file, "s", "t", "x", owner(), 1, "d"); err == nil {
		t.Error("create under a file succeeded")
	}
	// A List over a state whose journal is a file, not a dir.
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, "journal"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := List(state); err == nil {
		t.Error("List over a file-journal succeeded")
	}
}

func TestListWithNoBrokenFiles(t *testing.T) {
	state := t.TempDir()
	j, _ := Create(state, "sess-ok", "t", "x", owner(), 1, "d")
	j.Phase = Restored
	j.save()
	journals, broken, err := List(state)
	if err != nil || len(journals) != 1 || broken != nil {
		t.Errorf("clean list: %d journals, broken=%v, %v", len(journals), broken, err)
	}
}

func TestRemoveRealError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root removes anything")
	}
	if runtime.GOOS == "windows" {
		t.Skip("windows: chmod only sets the read-only attribute, which does not stop creating, renaming or removing files in a directory")
	}
	j, state := create(t)
	j.Phase = Restored
	if err := j.save(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(state, "journal")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := j.Remove(); err == nil {
		t.Error("remove from a read-only dir succeeded")
	}
}

// When the baseline and our setting point at the same endpoints, the proxy
// address cannot tell them apart; the rest of the settings do, so a session
// that only changed the bypass list is still told from the baseline.
func TestStepMatchesWithSameEndpoints(t *testing.T) {
	before := svc("Wi-Fi", 8080)
	before.Bypass = []string{"localhost"}
	after := before
	after.Bypass = []string{"localhost", "*.internal"}
	step := Step{Service: "Wi-Fi", Before: before, After: after}

	for name, tc := range map[string]struct {
		current           systemproxy.Service
		atBase, isApplied bool
	}{
		"the baseline":      {before, true, false},
		"what was applied":  {after, false, true},
		"another bypass":    {withBypass(before, "other"), false, false},
		"a SOCKS proxy":     {withSOCKS(after), false, false},
		"a PAC script":      {withPAC(before), false, false},
		"another service":   {renamed(before, "Ethernet"), false, false},
		"another entry id":  {withID(after, "x"), false, false},
		"auto-discovery on": {withDiscovery(before), false, false},
	} {
		atBase, applied := step.Matches(tc.current)
		if atBase != tc.atBase || applied != tc.isApplied {
			t.Errorf("%s: Matches = (%v, %v), want (%v, %v)", name, atBase, applied, tc.atBase, tc.isApplied)
		}
	}

	// With the endpoints different the answer is by endpoint alone.
	other := svc("Wi-Fi", 9999)
	if atBase, applied := (Step{Before: svc("Wi-Fi", 1), After: svc("Wi-Fi", 2)}).Matches(other); atBase || applied {
		t.Errorf("a third endpoint matched: (%v, %v)", atBase, applied)
	}
}

func withBypass(s systemproxy.Service, b ...string) systemproxy.Service { s.Bypass = b; return s }
func withSOCKS(s systemproxy.Service) systemproxy.Service {
	s.SOCKS = systemproxy.Proxy{Server: "127.0.0.1", Port: 1080, Enabled: true}
	return s
}
func withPAC(s systemproxy.Service) systemproxy.Service {
	s.PACURL, s.PACEnabled = "http://wpad/proxy.pac", true
	return s
}
func renamed(s systemproxy.Service, n string) systemproxy.Service { s.Name = n; return s }
func withID(s systemproxy.Service, id string) systemproxy.Service { s.ID = id; return s }
func withDiscovery(s systemproxy.Service) systemproxy.Service     { s.AutoDiscovery = true; return s }
