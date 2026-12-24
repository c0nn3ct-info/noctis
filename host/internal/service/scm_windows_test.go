package service

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// These run on a Windows machine. The SCM ones need an elevated
// administrator; they create, start, stop and delete a throwaway service,
// noctis-service-test, never touching noctis-broker.

const testServiceName = "noctis-service-test"

// The portable quoting is windows.EscapeArg, and the portable splitting is
// CommandLineToArgvW, word for word.
func TestCommandLineMatchesWindows(t *testing.T) {
	words := []string{"", "plain", `C:\Program Files\Noctis`, `a"b`, `a\"b`, `dir with\`, "tab\there", `\\.\pipe\noctis-broker`,
		`say "hi"`, `\\`, `"`, `x\\"y`, "S-1-5-21-1-2-3-1001"}
	for _, w := range words {
		if got, want := escapeArg(w), windows.EscapeArg(w); got != want {
			t.Errorf("escapeArg(%q) = %s, windows.EscapeArg = %s", w, got, want)
		}
	}
	for _, argv := range [][]string{
		append([]string{`C:\Program Files\Noctis\1.7.0-x\noctis-broker.exe`}, words...),
		{`C:\p.exe`, "--owner", "S-1-5-21-1-2-3-1001"},
	} {
		line := WindowsCommandLine(argv)
		want, err := windows.DecomposeCommandLine(line)
		if err != nil {
			t.Fatal(err)
		}
		got, err := splitWindowsCommandLine(line)
		if err != nil || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got, argv) {
			t.Errorf("%s\n ours    %q (%v)\n windows %q", line, got, err, want)
		}
	}
}

func TestSCMConstants(t *testing.T) {
	if startAutomatic != windows.SERVICE_AUTO_START || errorNormal != windows.SERVICE_ERROR_NORMAL ||
		sidUnrestricted != windows.SERVICE_SID_TYPE_UNRESTRICTED || stateStopped != uint32(svc.Stopped) ||
		stateStartPending != uint32(svc.StartPending) || stateStopPending != uint32(svc.StopPending) || stateRunning != uint32(svc.Running) {
		t.Fatal("a Win32 value drifted from x/sys")
	}
}

func needAdmin(t *testing.T) {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs an elevated administrator")
	}
}

// renamed is the real SCM with every service name replaced by the test's.
type renamed struct{ scmConn }

func (r renamed) Open(string) (scmService, error) { return r.scmConn.Open(testServiceName) }
func (r renamed) Create(_ string, c winServiceConfig) (scmService, error) {
	return r.scmConn.Create(testServiceName, c)
}

func testPlatform() WindowsPlatform {
	return WindowsPlatform{connect: func() (scmConn, error) {
		c, err := connectSCM()
		if err != nil {
			return nil, err
		}
		return renamed{c}, nil
	}}
}

// removeTestService deletes a throwaway service a killed run left.
func removeTestService(t *testing.T) {
	m, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Disconnect()
	if s, err := m.OpenService(testServiceName); err == nil {
		_, _ = s.Control(svc.Stop)
		_ = s.Delete()
		s.Close()
		time.Sleep(500 * time.Millisecond)
	}
}

// TestSCMHelperService is the throwaway service's body: the test binary,
// started by the SCM with -test.run naming this test. Run any other way it
// does nothing.
func TestSCMHelperService(t *testing.T) {
	if ok, err := svc.IsWindowsService(); err != nil || !ok {
		t.Skip("the throwaway service's body; runs only under the SCM")
	}
	_ = svc.Run(testServiceName, helperHandler{})
	os.Exit(0)
}

type helperHandler struct{}

func (helperHandler) Execute(_ []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	s <- svc.Status{State: svc.StartPending}
	s <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			s <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			s <- svc.Status{State: svc.StopPending}
			return false, 0
		}
	}
	return false, 0
}

// The platform against the real SCM: the service is created as wanted, its
// configuration and recovery read back, updated in place, started, found
// loaded, stopped and deleted.
func TestWindowsPlatformOnTheSCM(t *testing.T) {
	needAdmin(t)
	removeTestService(t)
	t.Cleanup(func() { removeTestService(t) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := testPlatform()
	// A broker-shaped line first, to read the arguments back.
	want := BrokerArgs{Program: exe, Endpoint: `\\.\pipe\noctis-service-test`, State: `C:\ProgramData\Noctis Test`,
		Owners: []string{"S-1-5-21-1-2-3-1001"}, Core: `C:\Program Files\Noctis\x\sing-box.exe`, Digest: strings.Repeat("ab", 32)}
	line := WindowsCommandLine([]string{want.Program, "--endpoint", want.Endpoint, "--state", want.State, "--owner", want.Owners[0],
		"--capture-core", want.Core, "--capture-digest", want.Digest})
	if err := p.PlaceDefinition(nil, Layout{}, line); err != nil {
		t.Fatal(err)
	}
	if !p.Defined(nil) || p.Loaded(nil) {
		t.Fatal("a created service is not defined, or is running")
	}
	if got, err := p.ReadArgs(nil, Layout{}); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("read back %+v (%v)", got, err)
	}
	m, _ := mgr.Connect()
	defer m.Disconnect()
	s, err := m.OpenService(testServiceName)
	if err != nil {
		t.Fatal(err)
	}
	closeS := sync.OnceFunc(func() { s.Close() })
	defer closeS()
	cfg, err := s.Config()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BinaryPathName != line || cfg.StartType != mgr.StartAutomatic || cfg.DelayedAutoStart || cfg.ErrorControl != mgr.ErrorNormal ||
		!strings.EqualFold(cfg.ServiceStartName, "LocalSystem") || !reflect.DeepEqual(cfg.Dependencies, []string{"BFE"}) ||
		cfg.SidType != windows.SERVICE_SID_TYPE_UNRESTRICTED || cfg.DisplayName != serviceDisplayName || cfg.Description != serviceDescription {
		t.Fatalf("config = %+v", cfg)
	}
	actions, err := s.RecoveryActions()
	if err != nil || len(actions) != 3 {
		t.Fatalf("recovery %+v %v", actions, err)
	}
	for _, a := range actions {
		if a.Type != mgr.ServiceRestart || a.Delay != 2*time.Second {
			t.Fatalf("recovery action %+v", a)
		}
	}
	if reset, err := s.ResetPeriod(); err != nil || reset != 86400 {
		t.Fatalf("reset period %d %v", reset, err)
	}
	if on, err := s.RecoveryActionsOnNonCrashFailures(); err != nil || !on {
		t.Fatalf("non-crash failures %v %v", on, err)
	}

	// The helper line, updated in place, to run.
	helper := WindowsCommandLine([]string{exe, "-test.run=^TestSCMHelperService$"})
	if err := p.PlaceDefinition(nil, Layout{}, helper); err != nil {
		t.Fatal(err)
	}
	if text, err := p.Definition(nil); err != nil || text != helper {
		t.Fatalf("definition %q %v", text, err)
	}
	if err := p.Start(nil, Layout{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for st, _ := s.Query(); st.State != svc.Running; st, _ = s.Query() {
		if time.Now().After(deadline) {
			t.Fatalf("the helper did not come up: %+v", st)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !p.Loaded(nil) {
		t.Fatal("a running service is not loaded")
	}
	if pid, err := p.PID(nil); err != nil || pid == 0 {
		t.Fatalf("pid %d %v", pid, err)
	}
	if err := p.Restart(nil); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if err := p.Stop(nil); err != nil {
		t.Fatal(err)
	}
	if p.Loaded(nil) {
		t.Fatal("a stopped service is loaded")
	}
	if err := p.Stop(nil); err != nil {
		t.Fatalf("stopping a stopped service: %v", err)
	}
	// The SCM removes a deleted service only once every handle to it is
	// closed; until then it is marked for deletion and still answers. The
	// test's own handle goes first, or it would keep the service it checks
	// is gone.
	closeS()
	if what, err := p.RemoveDefinition(nil); err != nil || what == "" {
		t.Fatalf("remove %q %v", what, err)
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := testPlatform().ReadArgs(nil, Layout{}); !errors.Is(err, errServiceMissing) {
		t.Fatalf("a deleted service still answers: %v", err)
	}
}

// What the installer makes passes its own rules on a real filesystem, and a
// directory a user made does not.
func TestInstallerDirectoriesOnNTFS(t *testing.T) {
	needAdmin(t)
	root := t.TempDir()
	lay := WindowsLayout(root)
	for _, p := range []string{lay.Libexec, lay.State} {
		if err := secureDir(lay, p, 0); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if err := trustState(lay.State); err != nil {
		t.Fatal(err)
	}
	f := lay.Libexec + `\noctis-broker.exe`
	if err := os.WriteFile(f, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ownByAdmin(f); err != nil {
		t.Fatal(err)
	}
	if err := rootOnly(f); err != nil {
		t.Fatalf("an installed file: %v", err)
	}
	// The user's temp directory is the user's.
	if err := rootOnly(t.TempDir()); err == nil {
		t.Fatal("a user's directory passed")
	}
	// The stock ancestors pass as ancestors.
	for _, p := range []string{os.Getenv("SystemDrive") + `\`, os.Getenv("ProgramFiles"), os.Getenv("ProgramData")} {
		if err := rootAncestor(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	// A junction is a reparse point: refused as a leaf, judged as a link on the way.
	j := root + `\junction`
	if err := os.Symlink(lay.State, j); err == nil {
		if err := rootOnly(j); err == nil || !strings.Contains(err.Error(), "reparse") {
			t.Fatalf("a link passed as a leaf: %v", err)
		}
	}
}
