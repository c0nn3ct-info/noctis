package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"noctis/internal/broker/tun"
	"noctis/internal/privileged"
	"noctis/internal/service"
)

// scripted answers the service package's commands for these tests.
type scripted struct {
	loaded bool
	lsof   string
	calls  []string
}

func (s *scripted) Run(name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	s.calls = append(s.calls, line)
	switch {
	case strings.HasPrefix(line, "launchctl print"):
		if s.loaded {
			return nil, nil
		}
		return nil, errors.New("not loaded")
	case strings.HasPrefix(line, "launchctl bootstrap"):
		s.loaded = true
	case strings.HasPrefix(line, "launchctl bootout"):
		s.loaded = false
	case strings.HasPrefix(line, "lsof"):
		if s.lsof == "" {
			return nil, errors.New("exit 1")
		}
		return []byte(s.lsof), nil
	case line == "dscl . -read /Groups/noctis-gw PrimaryGroupID":
		return []byte("PrimaryGroupID: 380\n"), nil
	case strings.HasPrefix(line, "plutil -extract"):
		return nil, errors.New("no plist")
	}
	return nil, nil
}

func serviceSeams(t *testing.T) (*scripted, service.Layout) {
	t.Helper()
	pinDarwinBroker(t) // the scripted system and the layout are launchd's
	sys := &scripted{}
	lay := service.DarwinLayout(t.TempDir())
	lay.SkipOwnerCheck = true
	oldSys, oldLay, oldEuid, oldStatus, oldSelf, oldScutil := serviceSystem, serviceLayout, geteuid, brokerStatus, selfPath, scutilShow
	t.Cleanup(func() {
		serviceSystem, serviceLayout, geteuid, brokerStatus, selfPath, scutilShow = oldSys, oldLay, oldEuid, oldStatus, oldSelf, oldScutil
	})
	serviceSystem = sys
	serviceLayout = func() (service.Layout, error) { return lay, nil }
	geteuid = func() int { return 0 }
	brokerStatus = func(string) (privileged.StatusInfo, error) { return privileged.StatusInfo{}, errors.New("no answer") }
	scutilShow = func(string) (string, error) { return "  No such key\n", nil }
	src := filepath.Join(t.TempDir(), "noctis-broker")
	_ = os.WriteFile(src, []byte("broker"), 0o755)
	selfPath = func() (string, error) { return src, nil }
	return sys, lay
}

func coreFile(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "sing-box")
	_ = os.WriteFile(p, []byte("core"), 0o755)
	return p
}

// rootOwnedAt makes the endpoint stat answer root-owned for the readiness wait.
func rootOwnedAt(t *testing.T) {
	old := statEndpoint
	t.Cleanup(func() { statEndpoint = old })
	statEndpoint = func(string) (privileged.EndpointInfo, error) {
		return privileged.EndpointInfo{Socket: true, DirMode: os.ModeDir | 0o755}, nil
	}
}

func TestInstallSubcommandNeedsRoot(t *testing.T) {
	serviceSeams(t)
	geteuid = func() int { return 501 }
	var out strings.Builder
	err := run([]string{"install", "--version", "1.7.0", "--owner", "501", "--core", coreFile(t), "--core-version", "1.13.13"}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallSubcommandTakesSudoUID(t *testing.T) {
	sys, lay := serviceSeams(t)
	t.Setenv("SUDO_UID", "501")
	src, _ := selfPath()
	build, _ := buildID(src)
	// The service answers with this build once it is started.
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		if !sys.loaded {
			return privileged.StatusInfo{}, errors.New("no answer")
		}
		return privileged.StatusInfo{BrokerBuild: build}, nil
	}
	rootOwnedAt(t)
	var out strings.Builder
	if err := run([]string{"install", "--version", "1.7.0", "--core", coreFile(t), "--core-version", "1.13.13"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	r, _ := service.LoadReceipt(lay.Receipt)
	if r == nil || len(r.Owners) != 1 || r.Owners[0] != "501" {
		t.Fatalf("receipt %+v", r)
	}
	plist, _ := os.ReadFile(lay.Plist)
	if !strings.Contains(string(plist), "<string>--capture-digest</string>\n\t\t<string>"+r.CoreSHA256+"</string>") ||
		!strings.Contains(string(plist), "<string>"+lay.State+"</string>") || !strings.Contains(string(plist), "<string>380</string>") {
		t.Errorf("plist = %s", plist)
	}
	if !strings.Contains(out.String(), r.Dir) {
		t.Errorf("out = %q", out.String())
	}
	// Again: nothing to do, and it says so.
	out.Reset()
	if err := run([]string{"install", "--version", "1.7.0", "--core", coreFile(t), "--core-version", "1.13.13"}, &out, &out); err != nil || !strings.Contains(out.String(), "already installed") {
		t.Fatalf("second install: %v %q", err, out.String())
	}
}

func TestInstallSubcommandRefusals(t *testing.T) {
	serviceSeams(t)
	for name, args := range map[string][]string{
		"no owner":     {"install", "--version", "1.7.0", "--core", "/x", "--core-version", "1.13.13"},
		"no version":   {"install", "--owner", "501", "--core", "/x", "--core-version", "1.13.13"},
		"no core":      {"install", "--version", "1.7.0", "--owner", "501", "--core-version", "1.13.13"},
		"bad flag":     {"install", "--nope"},
		"bad sudo uid": {"install", "--version", "1.7.0", "--core", "/x", "--core-version", "1.13.13"},
		"stray word":   {"uninstall", "now"},
	} {
		if name == "bad sudo uid" {
			t.Setenv("SUDO_UID", "me")
		} else {
			t.Setenv("SUDO_UID", "")
		}
		var out strings.Builder
		if err := run(args, &out, &out); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBusyFromStatus(t *testing.T) {
	serviceSeams(t)
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		return privileged.StatusInfo{Scopes: []privileged.ScopeStatus{{Scope: "machine/tun", Kind: "tun"}}}, nil
	}
	if who, err := busy("/e"); err != nil || !strings.Contains(who, "machine/tun") {
		t.Fatalf("busy = %q (%v)", who, err)
	}
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		return privileged.StatusInfo{TUN: &privileged.TUNInfo{Phase: privileged.PhaseRecovering}}, nil
	}
	if who, _ := busy("/e"); !strings.Contains(who, "recovering") {
		t.Fatalf("busy = %q", who)
	}
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		return privileged.StatusInfo{TUN: &privileged.TUNInfo{Phase: privileged.PhaseOff}}, nil
	}
	if who, _ := busy("/e"); who != "" {
		t.Fatalf("an idle broker is busy: %q", who)
	}
}

// A service that does not answer has no live session to cut: installing over
// it is the repair, and its journal is the new service's to recover.
func TestBusyIgnoresJournalWhenNoAnswer(t *testing.T) {
	serviceSeams(t)
	if who, err := busy("/e"); who != "" || err != nil {
		t.Fatalf("busy = %q (%v)", who, err)
	}
}

func TestUnmanagedListener(t *testing.T) {
	sys, lay := serviceSeams(t)
	if pid, _ := unmanaged(lay)(); pid != 0 {
		t.Fatalf("no socket, pid %d", pid)
	}
	_ = os.MkdirAll(filepath.Dir(lay.Endpoint), 0o755)
	_ = os.WriteFile(lay.Endpoint, nil, 0o600)
	sys.lsof = "4242\n"
	if pid, _ := unmanaged(lay)(); pid != 4242 {
		t.Fatalf("pid %d", pid)
	}
	sys.loaded = true
	if pid, _ := unmanaged(lay)(); pid != 0 {
		t.Fatalf("launchd's own listener read as unmanaged: %d", pid)
	}
	sys.loaded, sys.lsof = false, ""
	if pid, _ := unmanaged(lay)(); pid != 0 {
		t.Fatalf("a stale socket read as a listener: %d", pid)
	}
}

func TestReadyWaitsForTheBuild(t *testing.T) {
	serviceSeams(t)
	rootOwnedAt(t)
	n := 0
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		n++
		if n < 3 {
			return privileged.StatusInfo{BrokerBuild: "old"}, nil
		}
		return privileged.StatusInfo{BrokerBuild: "new"}, nil
	}
	if err := ready("/e")("new", time.Second); err != nil || n != 3 {
		t.Fatalf("ready: %v after %d", err, n)
	}
	if err := ready("/e")("never", 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "never") {
		t.Fatalf("ready = %v", err)
	}
}

// The new build answering is not ready while its startup recovery is
// pending (review F6 4): an open pipe answers status all the same, and the
// install waits for the recovery, or refuses once the wait is over.
func TestReadyWaitsForAPendingRecovery(t *testing.T) {
	serviceSeams(t)
	rootOwnedAt(t)
	n := 0
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		n++
		if n < 3 {
			return privileged.StatusInfo{BrokerBuild: "new", TUN: &privileged.TUNInfo{Phase: privileged.PhaseRecovering, Pending: true}}, nil
		}
		return privileged.StatusInfo{BrokerBuild: "new", TUN: &privileged.TUNInfo{Phase: privileged.PhaseOff}}, nil
	}
	if err := ready("/e")("new", time.Second); err != nil || n != 3 {
		t.Fatalf("ready: %v after %d", err, n)
	}
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		return privileged.StatusInfo{BrokerBuild: "new", TUN: &privileged.TUNInfo{Phase: privileged.PhaseBlocked, Pending: true}}, nil
	}
	if err := ready("/e")("new", 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "still recovering the filter") {
		t.Fatalf("ready = %v", err)
	}
	// A capture held for its session's return is a ready broker.
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		return privileged.StatusInfo{BrokerBuild: "new", TUN: &privileged.TUNInfo{Phase: privileged.PhaseRecovering}}, nil
	}
	if err := ready("/e")("new", time.Second); err != nil {
		t.Fatalf("ready with a capture held: %v", err)
	}
}

func TestVerifyNeedsEmptyAnchorAndNoKey(t *testing.T) {
	serviceSeams(t)
	pf := &cmdPF{}
	fakeTUN(t, pf, nil)
	if err := verifyRestored(); err != nil {
		t.Fatal(err)
	}
	pf.rules = "block return out quick inet all"
	if err := verifyRestored(); err == nil || !strings.Contains(err.Error(), tun.Anchor) {
		t.Fatalf("a loaded anchor passed: %v", err)
	}
	pf.rules = ""
	scutilShow = func(string) (string, error) {
		return "<dictionary> {\n ServerAddresses : <array> {\n 0 : 172.19.0.2\n }\n}\n", nil
	}
	if err := verifyRestored(); err == nil || !strings.Contains(err.Error(), tun.DNSOverrideKey) {
		t.Fatalf("a DNS entry passed: %v", err)
	}
	scutilShow = func(string) (string, error) { return "", errors.New("scutil failed") }
	if err := verifyRestored(); err == nil {
		t.Fatal("an unreadable store passed")
	}
}

func TestRecoverForUninstall(t *testing.T) {
	serviceSeams(t)
	pf := &cmdPF{rules: "block return out quick inet all"}
	fakeTUN(t, pf, nil)
	dir := t.TempDir()
	var out strings.Builder
	if err := recoverForUninstall(service.BrokerArgs{State: dir, Endpoint: filepath.Join(dir, "run", "broker.sock")}, &out); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" && pf.flushed() == 0 {
		t.Error("a stray anchor was not flushed")
	}
	// No state directory at all: only the anchor is flushed.
	pf.flushes = 0
	if err := recoverForUninstall(service.BrokerArgs{State: filepath.Join(dir, "none")}, &out); err != nil || pf.flushed() != 1 {
		t.Fatalf("err %v, flushes %d", err, pf.flushed())
	}
}

func TestUninstallSubcommandStopsWhenNotRestored(t *testing.T) {
	_, lay := serviceSeams(t)
	pf := &cmdPF{}
	fakeTUN(t, pf, nil)
	_ = os.MkdirAll(lay.Libexec, 0o755)
	scutilShow = func(string) (string, error) { return "<dictionary> {}", nil }
	var out strings.Builder
	err := run([]string{"uninstall"}, &out, &out)
	if !errors.Is(err, service.ErrNotRestored) || !strings.Contains(err.Error(), service.UnblockCommandFor(runtime.GOOS)) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(lay.Libexec); err != nil {
		t.Error("files went while the network was not back")
	}
	scutilShow = func(string) (string, error) { return "  No such key\n", nil }
	out.Reset()
	if err := run([]string{"uninstall"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lay.Libexec); err == nil || !strings.Contains(out.String(), "removed") {
		t.Errorf("out = %q", out.String())
	}
	geteuid = func() int { return 501 }
	if err := run([]string{"uninstall"}, &out, &out); err == nil {
		t.Error("uninstall ran without root")
	}
}

func TestRecoverForUninstallFailures(t *testing.T) {
	serviceSeams(t)
	pf := &cmdPF{}
	fakeTUN(t, pf, nil)
	// A journal directory that is a file cannot hold the capture's directory.
	// That is the darwin placement (the capture directory under the state
	// directory), so the test pins it; the endpoint is absolute all the same.
	oldDir := captureDirIn
	t.Cleanup(func() { captureDirIn = oldDir })
	captureDirIn = func(state, runDir string) (string, bool, error) { return captureDirFor("darwin", state, runDir) }
	file := filepath.Join(t.TempDir(), "state")
	_ = os.WriteFile(file, nil, 0o600)
	var out strings.Builder
	if err := recoverForUninstall(service.BrokerArgs{State: file, Endpoint: filepath.Join(filepath.Dir(file), "broker.sock")}, &out); err == nil {
		t.Error("a state that is a file recovered")
	}
	dir := t.TempDir()
	pf.flushErr = errors.New("pfctl: permission denied")
	if err := recoverForUninstall(service.BrokerArgs{State: filepath.Join(dir, "none")}, &out); err == nil {
		t.Error("a failed flush passed")
	}
}

func TestVerifyAnchorUnreadable(t *testing.T) {
	serviceSeams(t)
	fakeTUN(t, &cmdPF{}, nil)
	old := tunPF
	t.Cleanup(func() { tunPF = old })
	tunPF = func(string) tun.PF { return &rulesErrPF{} }
	if err := verifyRestored(); err == nil {
		t.Fatal("an unreadable anchor passed")
	}
}

type rulesErrPF struct{ cmdPF }

func (*rulesErrPF) Rules(string) (string, error) { return "", errors.New("pfctl failed") }

func TestReadyRefusesAnUntrustedEndpoint(t *testing.T) {
	serviceSeams(t)
	old := statEndpoint
	t.Cleanup(func() { statEndpoint = old })
	statEndpoint = func(string) (privileged.EndpointInfo, error) {
		return privileged.EndpointInfo{Socket: true, OwnerUID: 501, DirMode: os.ModeDir | 0o755}, nil
	}
	if err := ready("/e")("b", 30*time.Millisecond); err == nil || !strings.Contains(err.Error(), "within") {
		t.Fatalf("ready = %v", err)
	}
	statEndpoint = func(string) (privileged.EndpointInfo, error) {
		return privileged.EndpointInfo{}, errors.New("nothing there")
	}
	if err := ready("/e")("b", 30*time.Millisecond); err == nil || !strings.Contains(err.Error(), "nothing there") {
		t.Fatalf("ready = %v", err)
	}
}

func TestInstallSubcommandSelfUnknown(t *testing.T) {
	serviceSeams(t)
	selfPath = func() (string, error) { return "", errors.New("no executable") }
	var out strings.Builder
	if err := run([]string{"install", "--version", "1", "--owner", "501", "--core", "/x", "--core-version", "1.13.13"}, &out, &out); err == nil {
		t.Fatal("installed without knowing itself")
	}
	selfPath = func() (string, error) { return "/nonexistent/noctis-broker", nil }
	if err := run([]string{"install", "--version", "1", "--owner", "501", "--core", "/x", "--core-version", "1.13.13"}, &out, &out); err == nil {
		t.Fatal("installed a missing file")
	}
}

// On linux the definition the installer places is the systemd unit, carrying
// the capture uid the install made.
func TestInstallRendersTheUnitOnLinux(t *testing.T) {
	old := serviceGOOS
	t.Cleanup(func() { serviceGOOS = old })
	serviceGOOS = "linux"
	a := service.BrokerArgs{Program: "/usr/libexec/noctis/noctis-broker", Endpoint: "/run/noctis/broker.sock",
		State: "/var/lib/noctis", Owners: []string{"1000"}, GID: 959, CaptureUID: 960, Core: "/opt/n/sing-box", Digest: digest}
	got := renderService(a)
	if !strings.Contains(got, "[Service]") || !strings.Contains(got, "--capture-uid 960") {
		t.Errorf("unit:\n%s", got)
	}
	serviceGOOS = "darwin"
	a.CaptureUID = 0 // macOS has none
	got = renderService(a)
	if !strings.Contains(got, "<plist") || strings.Contains(got, "--capture-uid") {
		t.Errorf("plist:\n%s", got)
	}
}

// rulesFakePF answers Rules with a fixed text and error; the rest is cmdPF's.
type rulesFakePF struct {
	cmdPF
	text string
	err  error
}

func (p *rulesFakePF) Rules(string) (string, error) { return p.text, p.err }

func TestVerifyRestoredLinux(t *testing.T) {
	absent := errors.New("nft -j list table inet noctis: exit status 1: Error: No such file or directory")
	noRules := func(string) ([]byte, error) { return []byte("[]"), nil }
	noIface := func(string) (*net.Interface, error) { return nil, errors.New("no such network interface") }
	cases := []struct {
		name    string
		pf      *rulesFakePF
		ipRules func(string) ([]byte, error)
		iface   func(string) (*net.Interface, error)
		want    string // empty: must pass
	}{
		{"all gone", &rulesFakePF{err: absent}, noRules, noIface, ""},
		{"table present", &rulesFakePF{text: "{}"}, noRules, noIface, "still loaded"},
		{"table unreadable", &rulesFakePF{err: errors.New("nft: permission denied")}, noRules, noIface, "permission denied"},
		{"rule in -4", &rulesFakePF{err: absent}, func(fam string) ([]byte, error) {
			if fam == "-4" {
				return []byte(`[{"priority":9000,"table":"2022"},{"priority":0,"table":"local"},{"table":"2022"}]`), nil
			}
			return []byte("[]"), nil
		}, noIface, "2 routing rule(s)"},
		{"-6 unsupported", &rulesFakePF{err: absent}, func(fam string) ([]byte, error) {
			if fam == "-6" {
				return nil, errors.New("exit status 2: Error: Address family not supported by protocol")
			}
			return []byte("[]"), nil
		}, noIface, ""},
		{"-6 other error", &rulesFakePF{err: absent}, func(fam string) ([]byte, error) {
			if fam == "-6" {
				return nil, errors.New("ip: boom")
			}
			return []byte("[]"), nil
		}, noIface, "boom"},
		{"iface present", &rulesFakePF{err: absent}, noRules, func(string) (*net.Interface, error) { return &net.Interface{}, nil }, "noctis0 still exists"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			serviceSeams(t)
			oldOS, oldPF, oldIP, oldIf := serviceGOOS, tunPF, verifyIPRules, verifyIface
			t.Cleanup(func() { serviceGOOS, tunPF, verifyIPRules, verifyIface = oldOS, oldPF, oldIP, oldIf })
			serviceGOOS = "linux"
			tunPF = func(string) tun.PF { return c.pf }
			verifyIPRules, verifyIface = c.ipRules, c.iface
			err := verifyRestored()
			if c.want == "" {
				if err != nil {
					t.Fatalf("verifyRestored = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("verifyRestored = %v, want %q", err, c.want)
			}
		})
	}
}

func TestVerifyRestoredOtherOS(t *testing.T) {
	serviceSeams(t)
	serviceGOOS = "plan9"
	if err := verifyRestored(); err == nil || !strings.Contains(err.Error(), "plan9") {
		t.Fatalf("verifyRestored = %v", err)
	}
}

// The keeper table goes with the uninstall, after the recovery succeeded; a
// failed removal is logged and does not fail the uninstall.
func TestUninstallRemovesTheConntrackKeeper(t *testing.T) {
	serviceSeams(t)
	fakeTUN(t, &cmdPF{}, nil)
	oldDir := captureDirIn
	t.Cleanup(func() { captureDirIn = oldDir })
	captureDirIn = func(state, runDir string) (string, bool, error) { return captureDirFor("darwin", state, runDir) }
	tunGOOS = "linux"
	dir := t.TempDir()
	args := service.BrokerArgs{State: dir, Endpoint: filepath.Join(dir, "run", "broker.sock")}
	log := &orderLog{}
	tunConntrack = recordingKeeper(log, nil)
	var out strings.Builder
	if err := recoverForUninstall(args, &out); err != nil {
		t.Fatal(err)
	}
	if got := log.get(); got != "delete table inet noctis-ct" {
		t.Errorf("keeper calls = %q", got)
	}
	log = &orderLog{}
	tunConntrack = recordingKeeper(log, errors.New("exit status 1"))
	out.Reset()
	if err := recoverForUninstall(args, &out); err != nil {
		t.Fatalf("a failed keeper removal failed the uninstall: %v", err)
	}
	if !strings.Contains(out.String(), "removing the connection tracking table failed") {
		t.Errorf("log: %q", out.String())
	}
	// A recovery that failed leaves the keeper in place.
	log = &orderLog{}
	tunConntrack = recordingKeeper(log, nil)
	file := filepath.Join(t.TempDir(), "state")
	_ = os.WriteFile(file, nil, 0o600)
	if err := recoverForUninstall(service.BrokerArgs{State: file, Endpoint: filepath.Join(filepath.Dir(file), "broker.sock")}, &out); err == nil {
		t.Fatal("a state that is a file recovered")
	}
	if log.get() != "" {
		t.Errorf("the keeper was removed after a failed recovery: %q", log.get())
	}
	// darwin has none.
	tunGOOS = "darwin"
	log = &orderLog{}
	if err := recoverForUninstall(args, &out); err != nil || log.get() != "" {
		t.Errorf("darwin: %v %q", err, log.get())
	}
}

// installOnLinux runs a first install as linux sees it, on the scripted
// launchd system: only the OS the note is gated on changes.
func installOnLinux(t *testing.T, tracking bool) string {
	t.Helper()
	sys, _ := serviceSeams(t)
	oldPlat, oldTrack := servicePlatform, trackingOn
	t.Cleanup(func() { servicePlatform, trackingOn = oldPlat, oldTrack })
	serviceGOOS = "linux"
	servicePlatform = func() (service.Platform, error) { return service.DarwinPlatform{}, nil }
	trackingOn = func() bool { return tracking }
	t.Setenv("SUDO_UID", "501")
	src, _ := selfPath()
	build, _ := buildID(src)
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		if !sys.loaded {
			return privileged.StatusInfo{}, errors.New("no answer")
		}
		return privileged.StatusInfo{BrokerBuild: build}, nil
	}
	rootOwnedAt(t)
	var out strings.Builder
	if err := run([]string{"install", "--version", "1.7.0", "--core", coreFile(t), "--core-version", "1.13.13"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	return out.String()
}

// Installing switches connection tracking on; a session opened before is then
// seen mid-stream and reset, which only the install can warn about.
func TestInstallNotesConnectionsOpenedBeforeWhenTrackingWasOff(t *testing.T) {
	if got := installOnLinux(t, false); !strings.Contains(got, "note: connections opened before this install") {
		t.Errorf("no note:\n%s", got)
	}
	if got := installOnLinux(t, true); strings.Contains(got, "connections opened before") {
		t.Errorf("note although tracking was already on:\n%s", got)
	}
}

func TestInstallSaysNothingAboutTrackingOnDarwin(t *testing.T) {
	sys, _ := serviceSeams(t)
	oldTrack := trackingOn
	t.Cleanup(func() { trackingOn = oldTrack })
	trackingOn = func() bool { return false }
	t.Setenv("SUDO_UID", "501")
	src, _ := selfPath()
	build, _ := buildID(src)
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		if !sys.loaded {
			return privileged.StatusInfo{}, errors.New("no answer")
		}
		return privileged.StatusInfo{BrokerBuild: build}, nil
	}
	rootOwnedAt(t)
	var out strings.Builder
	args := []string{"install", "--version", "1.7.0", "--core", coreFile(t), "--core-version", "1.13.13"}
	if err := run(args, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "connections opened before") {
		t.Errorf("darwin printed the note:\n%s", out.String())
	}
}

// Run through UAC, the broker has a console nobody sees: --log tees what it
// says, its failure included, into a file the CLI made and prints. The handle
// checks have tests of their own (uaclog_test.go); here the file is taken as
// the CLI's.
func TestServiceSubcommandsTeeToTheLog(t *testing.T) {
	sys, lay := serviceSeams(t)
	t.Setenv("SUDO_UID", "501")
	src, _ := selfPath()
	build, _ := buildID(src)
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		if !sys.loaded {
			return privileged.StatusInfo{}, errors.New("no answer")
		}
		return privileged.StatusInfo{BrokerBuild: build}, nil
	}
	rootOwnedAt(t)
	trustLogs(t, "501")
	tok := strings.Repeat("ab", 32)
	logFile := func() string {
		p := filepath.Join(t.TempDir(), "broker.log")
		_ = os.WriteFile(p, []byte(tok+"\n"), 0o600)
		return p
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }

	log := logFile()
	var out strings.Builder
	if err := run([]string{"install", "--version", "1.7.0", "--core", coreFile(t), "--core-version", "1.13.13",
		"--log", log, "--log-token", tok}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := read(log); !strings.HasPrefix(got, tok+"\n") || !strings.Contains(got, "installed") || !strings.Contains(out.String(), "installed") {
		t.Fatalf("log %q out %q", got, out.String())
	}

	// A refusal is in the log too, in main's words.
	geteuid = func() int { return 501 }
	log = logFile()
	err := run([]string{"uninstall", "--owner", "501", "--log", log, "--log-token", tok}, &out, &out)
	if err == nil || !strings.Contains(read(log), "noctis-broker: uninstall needs root") {
		t.Fatalf("err %v log %q", err, read(log))
	}
	geteuid = func() int { return 0 }
	_ = lay
}

// The arguments are checked before the log is opened (review B6): a refusal
// of one never reaches the file, and --log needs its token and its owner.
func TestServiceLogOpensAfterTheArguments(t *testing.T) {
	serviceSeams(t)
	trustLogs(t, "501")
	tok := strings.Repeat("ab", 32)
	log := filepath.Join(t.TempDir(), "broker.log")
	_ = os.WriteFile(log, []byte(tok+"\n"), 0o600)
	read := func() string { b, _ := os.ReadFile(log); return string(b) }
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"uninstall", "--owner", "501", "--log", log, "--log-token", tok, "planted text"}, "unexpected argument"},
		{[]string{"uninstall", "--owner", "planted text", "--log", log, "--log-token", tok}, "not a uid"},
		{[]string{"install", "--owner", "501", "--log", log, "--log-token", tok}, "needs --version and --core"},
		{[]string{"uninstall", "--owner", "501", "--log", log}, "needs --log-token"},
		{[]string{"uninstall", "--owner", "501", "--log", log, "--log-token", "planted"}, "64 lowercase hex"},
		{[]string{"uninstall", "--log", log, "--log-token", tok}, "needs --owner"},
	} {
		var out strings.Builder
		err := run(tc.args, &out, &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err %v, want %q", tc.args, err, tc.want)
		}
		if read() != tok+"\n" {
			t.Fatalf("%q reached the log: %q", tc.args, read())
		}
	}
}

// A log that fails its checks is not written, and the operation still runs.
func TestServiceRunsWithoutARefusedLog(t *testing.T) {
	sys, _ := serviceSeams(t)
	t.Setenv("SUDO_UID", "501")
	src, _ := selfPath()
	build, _ := buildID(src)
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		if !sys.loaded {
			return privileged.StatusInfo{}, errors.New("no answer")
		}
		return privileged.StatusInfo{BrokerBuild: build}, nil
	}
	rootOwnedAt(t)
	trustLogs(t, "1000") // the file is somebody else's
	tok := strings.Repeat("ab", 32)
	log := filepath.Join(t.TempDir(), "broker.log")
	_ = os.WriteFile(log, []byte(tok+"\n"), 0o600)
	var out, errw strings.Builder
	if err := run([]string{"install", "--version", "1.7.0", "--core", coreFile(t), "--core-version", "1.13.13",
		"--log", log, "--log-token", tok}, &out, &errw); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if b, _ := os.ReadFile(log); string(b) != tok+"\n" {
		t.Errorf("a refused log was written: %q", b)
	}
	if !strings.Contains(out.String(), "installed") || !strings.Contains(errw.String(), "not writing the log") {
		t.Errorf("out %q err %q", out.String(), errw.String())
	}
}
