package service

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// machine is a scratch root with a scripted launchd: it keeps whether the
// service is loaded, so bootout and bootstrap behave like the real ones.
type machine struct {
	*fakeSystem
	lay           Layout
	loaded        bool
	failBootstrap bool
	broker, core  string
	busy          string
	unmanaged     int
	readyBuild    string
	busyAsked     bool
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	root := t.TempDir()
	m := &machine{fakeSystem: newFake(), lay: DarwinLayout(root)}
	m.lay.SkipOwnerCheck = true
	src := t.TempDir()
	m.broker, m.core = filepath.Join(src, "noctis-broker"), filepath.Join(src, "sing-box")
	m.writeSources("broker v1", "core v1")
	m.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "PrimaryGroupID: 380\n", nil)
	m.handle = func(argv []string) (string, error, bool) {
		line := strings.Join(argv, " ")
		switch {
		case line == "launchctl print system/"+Label:
			if m.loaded {
				return "state = running", nil, true
			}
			return "", errors.New("Could not find service"), true
		case line == "launchctl bootout system/"+Label:
			m.loaded = false
			return "", nil, true
		case len(argv) == 4 && argv[0] == "launchctl" && argv[1] == "bootstrap":
			if m.failBootstrap {
				return "", errors.New("Bootstrap failed: 5: Input/output error"), true
			}
			m.loaded = true
			return "", nil, true
		case line == "launchctl enable system/"+Label:
			return "", nil, true
		case len(argv) == 3 && argv[0] == "plutil" && argv[1] == "-lint":
			return argv[2] + ": OK", nil, true
		}
		return "", nil, false
	}
	return m
}

func (m *machine) writeSources(broker, core string) {
	_ = os.WriteFile(m.broker, []byte(broker), 0o755)
	_ = os.WriteFile(m.core, []byte(core), 0o755)
}

func (m *machine) input(owner int) InstallInput {
	return InstallInput{
		Platform: DarwinPlatform{},
		Version:  "1.7.0", BrokerSrc: m.broker, CoreSrc: m.core, CoreVersion: "1.13.13", Owner: itoa(owner),
		Render: func(a BrokerArgs) string {
			return "plist " + a.Program + " " + a.Core + " " + a.Digest + " " + itoa(a.GID) + " " + ownersText(a.Owners)
		},
		Live: Live{
			Busy:      func() (string, error) { m.busyAsked = true; return m.busy, nil },
			Unmanaged: func() (int, error) { return m.unmanaged, nil },
			Ready: func(build string, _ time.Duration) error {
				m.readyBuild = build
				return nil
			},
		},
	}
}

func ownersText(o []string) string {
	return "owners=" + strings.Join(o, ",")
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstallFresh(t *testing.T) {
	m := newMachine(t)
	res, err := Install(m, m.lay, m.input(501))
	if err != nil {
		t.Fatal(err)
	}
	r := res.Receipt
	if res.Unchanged || r.Version != "1.7.0" || len(r.Build) != 12 || r.GID != 380 || r.GroupCreated || r.CoreVersion != "1.13.13" || ownersText(r.Owners) != "owners=501" {
		t.Fatalf("result = %+v", res)
	}
	dir := r.Dir
	if !strings.HasPrefix(dir, m.lay.VersionDir("1.7.0", r.Build)+"-") || len(filepath.Base(dir)) != len("1.7.0-")+12+1+8 || read(t, filepath.Join(dir, "noctis-broker")) != "broker v1" || read(t, filepath.Join(dir, "sing-box")) != "core v1" {
		t.Fatalf("version dir %q not populated", dir)
	}
	// Windows keeps no modes: its installer's descriptors are winsvc_test.go's.
	if fi, _ := os.Stat(filepath.Join(dir, "sing-box")); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
		t.Errorf("core mode %v", fi.Mode().Perm())
	}
	plist := read(t, m.lay.Plist)
	if !strings.Contains(plist, filepath.Join(dir, "noctis-broker")) || !strings.Contains(plist, filepath.Join(dir, "sing-box")+" "+r.CoreSHA256+" 380") {
		t.Errorf("plist = %q", plist)
	}
	if !strings.Contains(read(t, m.lay.Newsyslog), "noctis-broker.log") {
		t.Error("no log rotation")
	}
	if got, _ := LoadReceipt(m.lay.Receipt); got == nil || got.Dir != dir {
		t.Errorf("receipt = %+v", got)
	}
	if fi, err := os.Stat(m.lay.State); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 {
		t.Errorf("state dir: %v %v", fi, err)
	}
	if !m.ran("launchctl", "bootstrap", "system", m.lay.Plist) || !m.ran("launchctl", "enable", "system/"+Label) || m.ranPrefix("launchctl", "bootout") {
		t.Errorf("launchctl calls = %q", m.calls)
	}
	if m.readyBuild != r.Build {
		t.Errorf("waited for build %q", m.readyBuild)
	}
	if !m.ran("plutil", "-lint", filepath.Join(filepath.Dir(m.lay.Plist), filepath.Base(m.lay.Plist)+".new")) {
		t.Errorf("the plist was not linted before it went in place: %q", m.calls)
	}
}

func TestInstallUnchangedTouchesNothing(t *testing.T) {
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	m.calls, m.busy = nil, "session 4db4bc2d"
	res, err := Install(m, m.lay, m.input(501))
	if err != nil || !res.Unchanged {
		t.Fatalf("second install = %+v (%v)", res, err)
	}
	// Busy is asked now (it decides whether networkd may restart) but never refuses.
	if m.ranPrefix("launchctl", "bootout") || m.ranPrefix("launchctl", "bootstrap") {
		t.Errorf("an unchanged install did work: %q", m.calls)
	}
}

func TestInstallUnchangedStartsAStoppedService(t *testing.T) {
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	m.loaded = false
	res, err := Install(m, m.lay, m.input(501))
	if err != nil || !res.Unchanged || !m.loaded {
		t.Fatalf("a stopped service was left stopped: %+v (%v)", res, err)
	}
}

func TestInstallRefusesWhenBusy(t *testing.T) {
	m := newMachine(t)
	first, _ := Install(m, m.lay, m.input(501))
	before := read(t, m.lay.Plist)
	m.writeSources("broker v2", "core v1")
	m.busy = "session 4db4bc2d"
	_, err := Install(m, m.lay, m.input(501))
	if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "4db4bc2d") {
		t.Fatalf("err = %v", err)
	}
	if read(t, m.lay.Plist) != before {
		t.Error("the plist changed under a live session")
	}
	entries, _ := os.ReadDir(m.lay.Libexec)
	for _, e := range entries {
		if e.IsDir() && filepath.Join(m.lay.Libexec, e.Name()) != first.Receipt.Dir {
			t.Errorf("left %s behind", e.Name())
		}
	}
}

func TestInstallBusyUnknownIsBusy(t *testing.T) {
	m := newMachine(t)
	in := m.input(501)
	in.Live.Busy = func() (string, error) { return "", errors.New("journal unreadable") }
	if _, err := Install(m, m.lay, in); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallRefusesUnmanagedListener(t *testing.T) {
	m := newMachine(t)
	m.unmanaged = 4242
	_, err := Install(m, m.lay, m.input(501))
	if !errors.Is(err, ErrUnmanaged) || !strings.Contains(err.Error(), "4242") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(m.lay.Plist); err == nil {
		t.Error("a plist was placed beside a hand-run broker")
	}
}

func TestInstallRefusesUnqualifiedCore(t *testing.T) {
	m := newMachine(t)
	in := m.input(501)
	in.CoreVersion = "1.14.0"
	if _, err := Install(m, m.lay, in); !errors.Is(err, ErrUnqualifiedCore) || !strings.Contains(err.Error(), "1.14.0") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallUpdateReplacesAndPrunes(t *testing.T) {
	m := newMachine(t)
	first, _ := Install(m, m.lay, m.input(501))
	m.calls = nil
	m.writeSources("broker v2", "core v1")
	res, err := Install(m, m.lay, m.input(501))
	if err != nil || res.Unchanged || res.Receipt.Dir == first.Receipt.Dir {
		t.Fatalf("update = %+v (%v)", res, err)
	}
	if _, err := os.Stat(first.Receipt.Dir); err == nil {
		t.Error("the old version dir was kept")
	}
	out, boot := -1, -1
	for i, c := range m.calls {
		if len(c) > 1 && c[0] == "launchctl" && c[1] == "bootout" {
			out = i
		}
		if len(c) > 1 && c[0] == "launchctl" && c[1] == "bootstrap" {
			boot = i
		}
	}
	if out < 0 || boot < out {
		t.Errorf("bootout %d, bootstrap %d", out, boot)
	}
}

func TestInstallRollsBackWhenBootstrapFails(t *testing.T) {
	m := newMachine(t)
	first, _ := Install(m, m.lay, m.input(501))
	before := read(t, m.lay.Plist)
	m.writeSources("broker v2", "core v1")
	m.failBootstrap = true
	_, err := Install(m, m.lay, m.input(501))
	if err == nil || !strings.Contains(err.Error(), "Bootstrap failed") {
		t.Fatalf("err = %v", err)
	}
	if read(t, m.lay.Plist) != before {
		t.Error("the old plist was not put back")
	}
	if _, err := os.Stat(first.Receipt.Dir); err != nil {
		t.Error("the old version dir went with the failed update")
	}
	entries, _ := os.ReadDir(m.lay.Libexec)
	dirs := 0
	for _, e := range entries {
		if e.IsDir() {
			dirs++
		}
	}
	if dirs != 1 {
		t.Errorf("%d version dirs after a rollback", dirs)
	}
	if got, _ := LoadReceipt(m.lay.Receipt); got == nil || got.Dir != first.Receipt.Dir {
		t.Errorf("the receipt moved: %+v", got)
	}
	// The old plist was bootstrapped again after the failed one.
	n := 0
	for _, c := range m.calls {
		if len(c) > 1 && c[1] == "bootstrap" {
			n++
		}
	}
	if n < 3 {
		t.Errorf("the old service was not started again: %q", m.calls)
	}
}

func TestInstallFreshRollbackRemovesEverything(t *testing.T) {
	m := newMachine(t)
	m.failBootstrap = true
	if _, err := Install(m, m.lay, m.input(501)); err == nil {
		t.Fatal("a failed bootstrap succeeded")
	}
	if _, err := os.Stat(m.lay.Plist); err == nil {
		t.Error("a plist stayed after a failed first install")
	}
	entries, _ := os.ReadDir(m.lay.Libexec)
	for _, e := range entries {
		if e.IsDir() {
			t.Errorf("left %s", e.Name())
		}
	}
}

func TestInstallKeepsOwnersAndAddsCaller(t *testing.T) {
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(502)); err != nil {
		t.Fatal(err)
	}
	res, err := Install(m, m.lay, m.input(501))
	if err != nil || res.Unchanged || ownersText(res.Receipt.Owners) != "owners=501,502" {
		t.Fatalf("owners = %+v (%v)", res.Receipt.Owners, err)
	}
	if !strings.Contains(read(t, m.lay.Plist), "owners=501,502") {
		t.Error("the plist did not get the new owner")
	}
}

func TestInstallArgsKeepSpaces(t *testing.T) {
	m := newMachine(t)
	m.lay = DarwinLayout(filepath.Join(t.TempDir(), "a b"))
	m.lay.SkipOwnerCheck = true
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	for _, c := range m.calls {
		if c[0] == "plutil" && !strings.HasSuffix(c[2], ".plist.new") {
			t.Errorf("plutil got a split path: %q", c)
		}
	}
}

func TestInstallNotReadyRollsBack(t *testing.T) {
	m := newMachine(t)
	in := m.input(501)
	in.Live.Ready = func(string, time.Duration) error { return errors.New("no answer in 10s") }
	if _, err := Install(m, m.lay, in); err == nil || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(m.lay.Plist); err == nil {
		t.Error("a service that never answered was left installed")
	}
}
