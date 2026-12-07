package app

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"noctis/internal/privileged"
	"noctis/internal/service"
)

func pinWindowsProbe(t *testing.T) {
	t.Helper()
	old := probeGOOS
	probeGOOS = "windows"
	t.Cleanup(func() { probeGOOS = old })
}

// On Windows the definition is the SCM's, so the probe asks it (with query
// rights only) whether the service is there and whether it is switched off;
// the layout is Windows' own, never macOS's.
func TestWindowsServiceProbe(t *testing.T) {
	pinWindowsProbe(t)
	var q service.ServiceQuery
	var qerr error
	asked := ""
	p := systemServiceProbe{scm: func(name string) (service.ServiceQuery, error) { asked = name; return q, qerr }}
	lay := p.Layout()
	if lay.Exe != ".exe" || lay.Plist != "" || !strings.HasSuffix(lay.Libexec, "Noctis") || lay.Endpoint != privileged.DefaultEndpoint("windows") {
		t.Fatalf("layout = %+v", lay)
	}
	if p.Installed() || p.Disabled() {
		t.Fatal("a missing service is installed or disabled")
	}
	if asked != service.ServiceName {
		t.Errorf("asked about %q", asked)
	}
	q = service.ServiceQuery{Defined: true, StartType: 2, State: 4}
	if !p.Installed() || p.Disabled() {
		t.Fatal("a running automatic service is not installed or is disabled")
	}
	q.StartType = 4
	if !p.Disabled() {
		t.Fatal("a disabled service is not disabled")
	}
	q, qerr = service.ServiceQuery{Defined: true, StartType: 4}, errors.New("access is denied")
	if p.Installed() || p.Disabled() {
		t.Fatal("an unreadable service was taken for one")
	}
}

func TestWindowsSiblingBuildReadsTheExe(t *testing.T) {
	pinWindowsProbe(t)
	dir := t.TempDir()
	_ = os.WriteFile(dir+"/noctis-broker.exe", []byte("abc"), 0o755)
	p := systemServiceProbe{exe: func() (string, error) { return dir + "/noctis.exe", nil }}
	if got := p.SiblingBuild(); got != "ba7816bf8f01" {
		t.Errorf("sibling = %q", got)
	}
}

// A ServiceStatus on Windows takes "installed" from the probe, not a file.
func TestServiceStatusWindowsInstalled(t *testing.T) {
	a := testApp(t)
	lay := service.WindowsLayout(t.TempDir())
	a.Broker = statusLink{}
	a.Service = windowsProbe{lay: lay, installed: true}
	if s := a.ServiceStatus(); s.State != ServiceStopped {
		t.Fatalf("defined, not answering = %+v", s)
	}
	a.Service = windowsProbe{lay: lay, installed: true, disabled: true}
	if s := a.ServiceStatus(); s.State != ServiceDisabled {
		t.Fatalf("defined, disabled = %+v", s)
	}
	a.Service = windowsProbe{lay: lay}
	if s := a.ServiceStatus(); s.State != ServiceAbsent {
		t.Fatalf("not defined = %+v", s)
	}
}

type windowsProbe struct {
	lay                 service.Layout
	installed, disabled bool
}

func (p windowsProbe) Layout() service.Layout { return p.lay }
func (p windowsProbe) Disabled() bool         { return p.disabled }
func (p windowsProbe) SiblingBuild() string   { return "" }
func (p windowsProbe) Installed() bool        { return p.installed }

// The journal is the stranded capture's trace on Windows too, under
// %ProgramData%\Noctis. A stat this user is refused is no evidence, as on
// unix; the pipe leaves no trace behind, so there is no second sign to read.
func TestJournalPresent(t *testing.T) {
	env := func(k string) string {
		if k == "ProgramData" {
			return `D:\PD`
		}
		return ""
	}
	var asked string
	for _, c := range []struct {
		err  error
		want bool
	}{{nil, true}, {fs.ErrNotExist, false}, {fs.ErrPermission, false}} {
		stat := func(p string) (os.FileInfo, error) { asked = p; return nil, c.err }
		if got := journalPresent("windows", env, stat); got != c.want {
			t.Errorf("err %v: %v, want %v", c.err, got, c.want)
		}
	}
	if asked != `D:\PD\Noctis\tun.json` {
		t.Errorf("stat %q", asked)
	}
	if journalPresent("plan9", env, func(string) (os.FileInfo, error) { return nil, nil }) {
		t.Error("an OS with no state directory has a journal")
	}
	if socketTrace("windows", func(string) (os.FileInfo, error) { t.Fatal("a pipe was stat'ed"); return nil, nil }) {
		t.Error("a pipe was taken for a socket left behind")
	}
}
