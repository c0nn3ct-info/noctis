package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/domain"
	"noctis/internal/privileged"
	"noctis/internal/service"
)

type fakeProbe struct {
	lay      service.Layout
	disabled bool
	sibling  string
}

func (p fakeProbe) Layout() service.Layout { return p.lay }
func (p fakeProbe) Disabled() bool         { return p.disabled }
func (p fakeProbe) SiblingBuild() string   { return p.sibling }
func (p fakeProbe) Installed() bool {
	_, err := os.Stat(p.lay.Plist)
	return p.lay.Plist != "" && err == nil
}

// statusConn answers only a status, which is all ServiceStatus asks.
type statusConn struct {
	BrokerConn
	info privileged.StatusInfo
	err  error
}

func (c statusConn) Status() (privileged.StatusInfo, error) { return c.info, c.err }
func (c statusConn) Close() error                           { return nil }

type statusLink struct {
	trusted bool
	conn    statusConn
}

func (l statusLink) Endpoint() string { return "/var/run/noctis/broker.sock" }
func (l statusLink) Trusted() (bool, string) {
	return l.trusted, "nothing at /var/run/noctis/broker.sock"
}
func (l statusLink) Dial() (BrokerConn, error) { return l.conn, nil }

func serviceApp(t *testing.T, plist bool, link statusLink, p fakeProbe) *App {
	t.Helper()
	a := testApp(t)
	p.lay = service.DarwinLayout(t.TempDir())
	if plist {
		_ = os.MkdirAll(p.lay.Libexec, 0o755)
		_ = os.MkdirAll(strings.TrimSuffix(p.lay.Plist, "/"+service.Label+".plist"), 0o755)
		_ = os.WriteFile(p.lay.Plist, []byte("plist"), 0o644)
		_ = service.Receipt{Version: "1.7.0", Build: "ba7816bf8f01", Dir: p.lay.Libexec + "/1.7.0-ba7816bf8f01"}.Save(p.lay.Receipt)
	}
	a.Broker = link
	a.Service = p
	return a
}

func running() statusLink {
	return statusLink{trusted: true, conn: statusConn{info: privileged.StatusInfo{BrokerVersion: "1.7.0", BrokerBuild: "ba7816bf8f01"}}}
}

func TestServiceStatusAbsent(t *testing.T) {
	s := serviceApp(t, false, statusLink{}, fakeProbe{}).ServiceStatus()
	if s.State != ServiceAbsent || s.Receipt != nil || !strings.Contains(s.Reason, "broker.sock") {
		t.Fatalf("status = %+v", s)
	}
}

func TestServiceStatusRunning(t *testing.T) {
	s := serviceApp(t, true, running(), fakeProbe{sibling: "ba7816bf8f01"}).ServiceStatus()
	if s.State != ServiceRunning || s.Version != "1.7.0" || s.Build != "ba7816bf8f01" || s.Receipt == nil || s.Receipt.Version != "1.7.0" {
		t.Fatalf("status = %+v", s)
	}
}

func TestServiceStatusDisabled(t *testing.T) {
	s := serviceApp(t, true, statusLink{}, fakeProbe{disabled: true}).ServiceStatus()
	if s.State != ServiceDisabled {
		t.Fatalf("status = %+v", s)
	}
}

func TestServiceStatusStopped(t *testing.T) {
	s := serviceApp(t, true, statusLink{}, fakeProbe{}).ServiceStatus()
	if s.State != ServiceStopped || !strings.Contains(s.Reason, "broker.sock") {
		t.Fatalf("status = %+v", s)
	}
	l := running()
	l.conn.err = errors.New("EOF")
	if s := serviceApp(t, true, l, fakeProbe{}).ServiceStatus(); s.State != ServiceStopped || s.Reason != "EOF" {
		t.Fatalf("a service that will not answer = %+v", s)
	}
}

func TestServiceStatusNotOwner(t *testing.T) {
	l := running()
	l.conn.err = &privileged.Error{Code: privileged.CodeDenied, Message: "uid 502 is not an owner"}
	s := serviceApp(t, true, l, fakeProbe{}).ServiceStatus()
	if s.State != ServiceNotOwner || !strings.Contains(s.Reason, "502") {
		t.Fatalf("status = %+v", s)
	}
}

func TestServiceStatusOutdated(t *testing.T) {
	s := serviceApp(t, true, running(), fakeProbe{sibling: "000000000000"}).ServiceStatus()
	if s.State != ServiceOutdated || s.Build != "ba7816bf8f01" {
		t.Fatalf("status = %+v", s)
	}
	// No broker beside the CLI: nothing to compare with, so it is running.
	if s := serviceApp(t, true, running(), fakeProbe{}).ServiceStatus(); s.State != ServiceRunning {
		t.Fatalf("status = %+v", s)
	}
}

// A broker listening with no plist is somebody's hand-run one: it serves, so
// the state is running, and status says what answers.
func TestServiceStatusHandRun(t *testing.T) {
	if s := serviceApp(t, false, running(), fakeProbe{}).ServiceStatus(); s.State != ServiceRunning {
		t.Fatalf("status = %+v", s)
	}
}

func TestTUNRefusalNamesTheInstallCommand(t *testing.T) {
	a := testApp(t)
	a.Broker = refusingLink{reason: "no privileged component is listening: nothing at /var/run/noctis/broker.sock"}
	if r := a.tunUnavailable(domain.CoreSingBox); !strings.Contains(r, `run "noctis service install"`) {
		t.Errorf("reason = %q", r)
	}
	if p := a.PrivilegedComponent(); p.Service.State != ServiceAbsent {
		t.Errorf("privileged = %+v", p)
	}
}

// pinDarwinProbe makes the system probe read this machine as macOS, for the
// tests that model launchd whatever OS they run on.
func pinDarwinProbe(t *testing.T) {
	t.Helper()
	old := probeGOOS
	probeGOOS = "darwin"
	t.Cleanup(func() { probeGOOS = old })
}

func pinLinuxProbe(t *testing.T) {
	t.Helper()
	old := probeGOOS
	probeGOOS = "linux"
	t.Cleanup(func() { probeGOOS = old })
}

func TestLinuxServiceProbeDisabled(t *testing.T) {
	pinLinuxProbe(t)
	for out, want := range map[string]bool{
		"disabled": true, "masked": true, "masked-runtime": true, "linked": true, "linked-runtime": true,
		"enabled": false, "enabled-runtime": false, "static": false, "indirect": false, "alias": false,
		"generated": false, "transient": false, "not-found": false, "": false,
	} {
		p := systemServiceProbe{isEnabled: func() (string, error) { return out, errors.New("exit status 1") }}
		if got := p.Disabled(); got != want {
			t.Errorf("is-enabled %q: Disabled = %v, want %v", out, got, want)
		}
	}
	if (systemServiceProbe{}).Disabled() {
		t.Error("a probe without isEnabled read as disabled")
	}
}

// The real probe on a Linux box: it answers without failing or hanging.
func TestLinuxSystemServiceProbeOnThisMachine(t *testing.T) {
	if _, err := exec.LookPath("systemctl"); err != nil {
		t.Skip("no systemctl on PATH")
	}
	pinLinuxProbe(t)
	p := newSystemServiceProbe()
	_ = p.Disabled()
	if !strings.HasSuffix(p.Layout().Plist, "/etc/systemd/system/info.c0nn3ct.noctis.broker.service") {
		t.Errorf("layout = %+v", p.Layout())
	}
}

func TestLinuxServiceProbeLayout(t *testing.T) {
	pinLinuxProbe(t)
	got := filepath.ToSlash(systemServiceProbe{}.Layout().Plist)
	if !strings.HasSuffix(got, "/etc/systemd/system/info.c0nn3ct.noctis.broker.service") {
		t.Errorf("plist = %q", got)
	}
}

func TestSystemServiceProbe(t *testing.T) {
	pinDarwinProbe(t)
	p := systemServiceProbe{disabledList: func() (string, error) {
		return "\tdisabled services = {\n\t\t\"info.c0nn3ct.noctis.broker\" => disabled\n\t\t\"x\" => enabled\n\t}\n", nil
	}, exe: func() (string, error) { return "/nowhere/noctis", nil }}
	if !p.Disabled() || p.SiblingBuild() != "" || filepath.ToSlash(p.Layout().Plist) != filepath.ToSlash(privileged.SystemRoot())+"/Library/LaunchDaemons/info.c0nn3ct.noctis.broker.plist" {
		t.Fatalf("probe disabled=%v sibling=%q", p.Disabled(), p.SiblingBuild())
	}
	p.disabledList = func() (string, error) { return "\"info.c0nn3ct.noctis.broker\" => enabled\n", nil }
	if p.Disabled() {
		t.Error("an enabled service read as disabled")
	}
	p.disabledList = func() (string, error) { return "", errors.New("launchctl failed") }
	if p.Disabled() {
		t.Error("an unreadable list read as disabled")
	}
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "noctis-broker"), []byte("abc"), 0o755)
	p.exe = func() (string, error) { return filepath.Join(dir, "noctis"), nil }
	if p.SiblingBuild() != "ba7816bf8f01" {
		t.Errorf("sibling = %q", p.SiblingBuild())
	}
	p.exe = func() (string, error) { return "", errors.New("no exe") }
	if p.SiblingBuild() != "" {
		t.Error("a missing executable has a sibling")
	}
}

func TestTUNSupportedNamesTheInstallCommand(t *testing.T) {
	a := testApp(t)
	a.Broker = refusingLink{reason: "nothing at /var/run/noctis/broker.sock"}
	if ok, r := a.TUNSupported(); ok || !strings.Contains(r, `run "noctis service install"`) {
		t.Errorf("TUNSupported = %v %q", ok, r)
	}
	if a.ServiceLayout().Libexec == "" {
		t.Error("no layout")
	}
}

// The real probe runs against this machine: whatever it answers, it answers
// without failing, and the app falls back to it when no probe is set.
func TestSystemServiceProbeOnThisMachine(t *testing.T) {
	pinDarwinProbe(t)
	p := newSystemServiceProbe()
	_ = p.Disabled()
	if filepath.ToSlash(p.Layout().Libexec) != filepath.ToSlash(privileged.SystemRoot())+"/usr/local/libexec/noctis" {
		t.Errorf("layout = %+v", p.Layout())
	}
	a := testApp(t)
	a.Service = nil
	if _, ok := a.serviceProbe().(systemServiceProbe); !ok {
		t.Error("no probe set did not mean this machine")
	}
}

func TestServiceStatusDialFailsOrHasNoStatus(t *testing.T) {
	a := serviceApp(t, true, statusLink{}, fakeProbe{})
	a.Broker = trustedLink{path: "/e", dialErr: errors.New("refused")}
	if s := a.ServiceStatus(); s.State != ServiceStopped || s.Reason != "refused" {
		t.Fatalf("status = %+v", s)
	}
	a.Broker = trustedLink{path: "/e", dial: func() (BrokerConn, error) { return &recordingConn{}, nil }}
	if s := a.ServiceStatus(); s.State != ServiceRunning {
		t.Fatalf("a connection without status = %+v", s)
	}
}

// The Login Items switch, measured on macOS 27: switched off, launchd's
// override list still says enabled, the job is unloaded, and an unprivileged
// launchctl print says it cannot find it. Unloaded with its plist in place is
// what "turned off" is.
func TestSystemServiceProbeReadsAnUnloadedServiceAsOff(t *testing.T) {
	pinDarwinProbe(t)
	enabled := func() (string, error) { return "\"info.c0nn3ct.noctis.broker\" => enabled\n", nil }
	p := systemServiceProbe{disabledList: enabled, printJob: func() (string, error) {
		return "Bad request.\nCould not find service \"info.c0nn3ct.noctis.broker\" in domain for system\n", errors.New("exit status 113")
	}}
	if !p.Disabled() {
		t.Error("an unloaded service read as on")
	}
	p.printJob = func() (string, error) {
		return "system/info.c0nn3ct.noctis.broker = {\n\tstate = running\n\tpid = 13191\n", nil
	}
	if p.Disabled() {
		t.Error("a loaded service read as off")
	}
	p.printJob = func() (string, error) { return "", errors.New("launchctl missing") }
	if p.Disabled() {
		t.Error("an unanswered print read as off")
	}
}
