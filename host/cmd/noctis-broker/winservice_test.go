package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"noctis/internal/broker/tun"
	"noctis/internal/privileged"
	"noctis/internal/service"
)

const (
	sidA = "S-1-5-21-1-2-3-1001"
	sidB = "S-1-5-21-1-2-3-1002"
)

// pinWindowsBroker makes the broker's GOOS seams take the Windows paths,
// whatever machine runs the test.
func pinWindowsBroker(t *testing.T) {
	t.Helper()
	oldT, oldS, oldO := tunGOOS, serviceGOOS, ownerGOOS
	t.Cleanup(func() { tunGOOS, serviceGOOS, ownerGOOS = oldT, oldS, oldO })
	tunGOOS, serviceGOOS, ownerGOOS = "windows", "windows", "windows"
}

func TestRenderServiceOnWindows(t *testing.T) {
	pinWindowsBroker(t)
	dir := `C:\Program Files\Noctis\1.7.0-ba7816bf8f01-0123abcd`
	got := renderService(service.BrokerArgs{Program: dir + `\noctis-broker.exe`, Endpoint: `\\.\pipe\noctis-broker`,
		State: `C:\ProgramData\Noctis`, Owners: []string{sidA, sidB}, Core: dir + `\sing-box.exe`, Digest: digest})
	want := `"` + dir + `\noctis-broker.exe" --endpoint \\.\pipe\noctis-broker --state C:\ProgramData\Noctis` +
		` --owner ` + sidA + ` --owner ` + sidB + ` --capture-core "` + dir + `\sing-box.exe" --capture-digest ` + digest
	if got != want {
		t.Fatalf("command line\n got %s\nwant %s", got, want)
	}
}

func TestManifestWindowsService(t *testing.T) {
	pinWindowsBroker(t)
	t.Setenv("ProgramData", "")
	if manifestKinds["windows-service"] != "windows" {
		t.Fatal("no windows-service kind")
	}
	var out, errw strings.Builder
	if err := run([]string{"--manifest", "windows-service", "--owner", sidA, "--program", `C:\Program Files\Noctis\noctis-broker.exe`}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	want := `"C:\Program Files\Noctis\noctis-broker.exe" --endpoint \\.\pipe\noctis-broker --state C:\ProgramData\Noctis --owner ` + sidA + "\n"
	if out.String() != want {
		t.Fatalf("manifest\n got %q\nwant %q", out.String(), want)
	}
	// A Windows service names owners by SID, launchd and systemd by uid.
	if err := run([]string{"--manifest", "systemd", "--owner", sidA}, &out, &errw); err == nil || !strings.Contains(err.Error(), "not a uid") {
		t.Fatalf("a SID in a unit: %v", err)
	}
	ownerGOOS = "linux"
	if err := run([]string{"--manifest", "windows-service", "--owner", "1000"}, &out, &errw); err == nil || !strings.Contains(err.Error(), "not a SID") {
		t.Fatalf("a uid in a windows service: %v", err)
	}
}

// On Windows the filter lets the core out by path: no gateway gid, no capture
// uid, and the core and its digest go together.
func TestTUNFlagsOnWindows(t *testing.T) {
	pinWindowsBroker(t)
	core := filepath.Join(t.TempDir(), "sing-box.exe")
	if err := (tunFlags{Core: core, Digest: digest}).validate(); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		f    tunFlags
		want string
	}{
		"gid":       {tunFlags{GID: 4242, Core: core, Digest: digest}, "not used on windows"},
		"uid":       {tunFlags{UID: 960, Core: core, Digest: digest}, "linux only"},
		"core only": {tunFlags{Core: core}, "go together"},
		"relative":  {tunFlags{Core: "sing-box.exe", Digest: digest}, "not an absolute path"},
		"digest":    {tunFlags{Core: core, Digest: "ABC"}, "lowercase hex"},
	} {
		if err := tc.f.validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	in := manifestInput{Program: `C:\nb.exe`, Endpoint: "e", State: "s", Owners: []string{sidA}, TUN: tunFlags{Core: core, Digest: digest}}
	if line := windowsService(in); strings.Contains(line, "gateway-gid") || !strings.Contains(line, "--capture-digest "+digest) {
		t.Fatalf("command line %s", line)
	}
}

// fakeWinPlatform is the SCM as the broker's commands see it.
type fakeWinPlatform struct {
	def                    string
	running                bool
	pid                    int
	stops, starts, removes int
	stopErr                error
	kills                  int
	killErr                error  // ending the service's process fails
	queryErr               error  // the SCM cannot say whether the service runs
	onStop                 func() // what the service does as it stops

	// The SCM's record of the service while it runs (review F6 1 and 6).
	state      uint32 // its state; 0 is running
	program    string // the binary its configuration starts; "" is fakeProgram
	image      string // the image of the process the SCM names; "" is the program
	stuck      bool   // the SCM never reports it stopped once its process is ended
	held       bool   // its restart after a failure is taken away
	holdErr    error  // taking it away fails
	restoreErr error  // putting it back fails
	onRestore  func() // what has happened by the time it is put back
	events     []string
}

const fakeProgram = `C:\Program Files\Noctis\1.7.0-ba7816bf8f01-0123abcd\noctis-broker.exe`

// fakeProc is the service's process as unblock opens it.
type fakeProc struct {
	t   *testing.T
	p   *fakeWinPlatform
	pid int
}

func (f *fakeProc) Image() (string, error) {
	if f.p.image != "" {
		return f.p.image, nil
	}
	return f.p.prog(), nil
}

func (f *fakeProc) End(time.Duration) error {
	if f.pid != f.p.pid {
		return fmt.Errorf("asked to end %d, not the service's %d", f.pid, f.p.pid)
	}
	f.p.kills++
	f.p.events = append(f.p.events, "end")
	if !f.p.held {
		f.t.Error("the service's process was ended while the SCM could still restart it")
	}
	if f.p.killErr != nil {
		return f.p.killErr
	}
	f.p.running = false
	return nil
}

func (f *fakeProc) Close() error { return nil }

func (p *fakeWinPlatform) prog() string {
	if p.program != "" {
		return p.program
	}
	return fakeProgram
}

func (p *fakeWinPlatform) EnsureAccount(service.System) (service.Account, error) {
	return service.Account{}, nil
}
func (p *fakeWinPlatform) AccountInUse(service.System) bool { return true }
func (p *fakeWinPlatform) DeleteAccount(service.System) error {
	return nil
}
func (p *fakeWinPlatform) PlaceDefinition(_ service.System, _ service.Layout, text string) error {
	p.def = text
	return nil
}
func (p *fakeWinPlatform) Loaded(service.System) bool { return p.running }
func (p *fakeWinPlatform) Running(service.System) (bool, error) {
	if p.queryErr != nil {
		return false, p.queryErr
	}
	return p.running, nil
}
func (p *fakeWinPlatform) Stop(service.System) error {
	p.events = append(p.events, "stop")
	if p.stopErr != nil {
		return p.stopErr
	}
	p.stops++
	p.running = false
	if p.onStop != nil {
		p.onStop()
	}
	return nil
}
func (p *fakeWinPlatform) Start(service.System, service.Layout) error {
	p.starts++
	p.running = true
	return nil
}
func (p *fakeWinPlatform) Restart(service.System) error { return nil }
func (p *fakeWinPlatform) ReadArgs(service.System, service.Layout) (service.BrokerArgs, error) {
	return service.BrokerArgs{}, errors.New("not read here")
}
func (p *fakeWinPlatform) Defined(service.System) bool { return p.def != "" }
func (p *fakeWinPlatform) Definition(service.System) (string, error) {
	return p.def, nil
}
func (p *fakeWinPlatform) RemoveDefinition(service.System) (string, error) {
	p.removes++
	p.def = ""
	return "service noctis-broker", nil
}
func (p *fakeWinPlatform) PID(service.System) (int, error) { return p.pid, nil }

// windowsSeams runs the broker's service commands over a scratch Windows
// layout and a fake SCM, as an elevated administrator.
func windowsSeams(t *testing.T) (*fakeWinPlatform, service.Layout) {
	t.Helper()
	pinWindowsBroker(t)
	lay := service.WindowsLayout(t.TempDir())
	lay.SkipOwnerCheck = true
	plat := &fakeWinPlatform{}
	oldLay, oldPlat, oldElev, oldStatus, oldSelf, oldStat, oldPIDs := serviceLayout, servicePlatform, windowsElevated, brokerStatus, selfPath, statEndpoint, brokerPIDs
	oldRec, oldOpen, oldHold, oldWait, oldPoll := serviceRecord, openProcess, holdRestarts, endWait, stoppedPoll
	t.Cleanup(func() {
		serviceLayout, servicePlatform, windowsElevated, brokerStatus, selfPath, statEndpoint, brokerPIDs = oldLay, oldPlat, oldElev, oldStatus, oldSelf, oldStat, oldPIDs
		serviceRecord, openProcess, holdRestarts, endWait, stoppedPoll = oldRec, oldOpen, oldHold, oldWait, oldPoll
	})
	endWait, stoppedPoll = 50*time.Millisecond, time.Millisecond
	// The SCM's record: the fake's state and pid while it runs, stopped with
	// no process once its process is ended (unless it is stuck).
	serviceRecord = func() (svcRecord, error) {
		switch {
		case plat.running:
			state := plat.state
			if state == 0 {
				state = svcRunning
			}
			return svcRecord{State: state, PID: uint32(plat.pid), Program: plat.prog()}, nil
		case plat.stuck:
			return svcRecord{State: svcStopPending, Program: plat.prog()}, nil
		}
		return svcRecord{State: svcStopped, Program: plat.prog()}, nil
	}
	openProcess = func(pid int) (svcProcess, error) { return &fakeProc{t: t, p: plat, pid: pid}, nil }
	holdRestarts = func() (func() error, error) {
		plat.events = append(plat.events, "hold")
		if plat.holdErr != nil {
			return nil, plat.holdErr
		}
		plat.held = true
		return func() error {
			plat.events = append(plat.events, "restore")
			if plat.onRestore != nil {
				plat.onRestore()
			}
			plat.held = false
			return plat.restoreErr
		}, nil
	}
	serviceLayout = func() (service.Layout, error) { return lay, nil }
	servicePlatform = func() (service.Platform, error) { return plat, nil }
	windowsElevated = func() bool { return true }
	brokerPIDs = func() ([]int, error) { return nil, nil }
	statEndpoint = func(string) (privileged.EndpointInfo, error) {
		if !plat.running {
			return privileged.EndpointInfo{}, privileged.ErrNoBroker
		}
		return privileged.EndpointInfo{Pipe: true, OwnerUID: -1, DirOwnerUID: -1}, nil
	}
	src := filepath.Join(t.TempDir(), "noctis-broker.exe")
	_ = os.WriteFile(src, []byte("broker"), 0o755)
	selfPath = func() (string, error) { return src, nil }
	build, _ := buildID(src)
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		if !plat.running {
			return privileged.StatusInfo{}, errors.New("no answer")
		}
		return privileged.StatusInfo{BrokerBuild: build}, nil
	}
	return plat, lay
}

func TestInstallSubcommandOnWindows(t *testing.T) {
	plat, lay := windowsSeams(t)
	core := filepath.Join(t.TempDir(), "sing-box.exe")
	_ = os.WriteFile(core, []byte("core"), 0o755)
	args := []string{"install", "--version", "1.7.0", "--core", core, "--core-version", "1.13.13"}
	var out strings.Builder
	if err := run(args, &out, &out); err == nil || !strings.Contains(err.Error(), "SID of the user") {
		t.Fatalf("no owner: %v", err)
	}
	if err := run(append(args, "--owner", "501"), &out, &out); err == nil || !strings.Contains(err.Error(), "not a SID") {
		t.Fatalf("a uid owner: %v", err)
	}
	windowsElevated = func() bool { return false }
	if err := run(append(args, "--owner", sidA), &out, &out); err == nil || !strings.Contains(err.Error(), "elevated prompt") {
		t.Fatalf("not elevated: %v", err)
	}
	windowsElevated = func() bool { return true }
	out.Reset()
	if err := run(append(args, "--owner", sidA), &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	r, _ := service.LoadReceipt(lay.Receipt)
	if r == nil || len(r.Owners) != 1 || r.Owners[0] != sidA {
		t.Fatalf("receipt %+v", r)
	}
	if !strings.Contains(out.String(), "installed "+r.Dir+" (owners ["+sidA+"])") || strings.Contains(out.String(), "gateway gid") {
		t.Fatalf("out = %q", out.String())
	}
	if !strings.HasPrefix(plat.def, `"`+lay.BrokerIn(r.Dir)+`" --endpoint \\.\pipe\noctis-broker`) || strings.Contains(plat.def, "gateway-gid") ||
		!strings.Contains(plat.def, "--owner "+sidA) || !plat.running {
		t.Fatalf("service %+v", plat)
	}
}

func TestUnblockOnWindows(t *testing.T) {
	plat, lay := windowsSeams(t)
	if err := os.MkdirAll(lay.State, 0o700); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(lay.State, "tun.json")
	if err := os.WriteFile(journal, []byte(`{"Phase":"active"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pf := &cmdPF{rules: "v4 1 block"}
	fakeTUN(t, pf, nil)
	plat.running = true
	cleaned, flushed, cleared := 0, 0, 0
	tunCleanRoutes = func() func() error { return func() error { cleaned++; return nil } }
	tunClearDevice = func() func() error { return func() error { cleared++; return nil } }
	oldDev := verifyCaptureDevice
	t.Cleanup(func() { verifyCaptureDevice = oldDev })
	verifyCaptureDevice = func() (string, error) { return `SWD\WINTUN\{A8A7794D-DE81-86D7-B27E-8A475009199B}`, nil }
	oldFlush := flushDNSCache
	t.Cleanup(func() { flushDNSCache = oldFlush })
	flushDNSCache = func() error { flushed++; return nil }
	var out strings.Builder
	if err := run([]string{"unblock"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if _, err := os.Stat(journal); !os.IsNotExist(err) {
		t.Fatalf("journal still at its startup path: %v", err)
	}
	moved, err := filepath.Glob(journal + ".corrupt-*")
	if err != nil || len(moved) != 1 || !strings.Contains(out.String(), "set aside the capture journal") {
		t.Fatalf("journal retirement: %v, %v\n%s", moved, err, out.String())
	}
	if plat.stops != 1 || pf.flushed() != 1 || cleaned != 1 || flushed != 1 || cleared != 1 {
		t.Fatalf("stops %d flushes %d routes %d dns %d devices %d", plat.stops, pf.flushed(), cleaned, flushed, cleared)
	}
	for _, want := range []string{"stopped the service noctis-broker", "removed Noctis' WFP filters, sublayer and provider",
		"removed the routes left on noctis0", `removed SWD\WINTUN\{A8A7794D-DE81-86D7-B27E-8A475009199B}, the device of noctis0 a stopped capture core left`, "flushed the DNS cache"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("out is missing %q:\n%s", want, out.String())
		}
	}
	// A step that fails does not stop the others, and the error names it.
	out.Reset()
	plat.running = true
	pf.flushErr = errors.New("wfp: deleting the sublayer: access denied")
	tunCleanRoutes = func() func() error { return nil }
	tunClearDevice = func() func() error {
		return func() error { return errors.New("removing noctis0's device: SetupDiCallClassInstaller: denied") }
	}
	err = run([]string{"unblock"}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "access denied") ||
		!strings.Contains(err.Error(), "SetupDiCallClassInstaller") || flushed != 2 {
		t.Fatalf("%v (dns flushes %d)\n%s", err, flushed, out.String())
	}
	// A device that is present is held by something and is left, which is
	// no failure.
	out.Reset()
	plat.running, plat.stopErr, pf.flushErr = false, nil, nil
	tunClearDevice = func() func() error {
		return func() error { return fmt.Errorf("%w: noctis0's device", tun.ErrCaptureDeviceInUse) }
	}
	if err := run([]string{"unblock"}, &out, &out); err != nil || !strings.Contains(out.String(), "left noctis0's adapter: it is present") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	// Nothing was left.
	out.Reset()
	verifyCaptureDevice = func() (string, error) { return "", nil }
	tunClearDevice = func() func() error { return func() error { return nil } }
	if err := run([]string{"unblock"}, &out, &out); err != nil || !strings.Contains(out.String(), "no device of noctis0 was left") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	tunClearDevice = func() func() error { return nil }
	// Not running is not a failure.
	out.Reset()
	plat.running, plat.stopErr, pf.flushErr = false, nil, nil
	if err := run([]string{"unblock"}, &out, &out); err != nil || !strings.Contains(out.String(), "was not running") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	windowsElevated = func() bool { return false }
	if err := run([]string{"unblock"}, &out, &out); err == nil || !strings.Contains(err.Error(), "administrator") {
		t.Fatalf("not elevated: %v", err)
	}
	windowsElevated = func() bool { return true }
	if err := run([]string{"unblock", "now"}, &out, &out); err == nil {
		t.Fatal("a stray word was accepted")
	}
	serviceGOOS = "linux"
	if err := run([]string{"unblock"}, &out, &out); err == nil || !strings.Contains(err.Error(), service.UnblockCommandLinux) {
		t.Fatalf("on linux: %v", err)
	}
}

// unblockScene is a Windows machine left blocked: an active journal, the
// filter loaded, and counters on every cleanup step.
type unblockScene struct {
	plat                      *fakeWinPlatform
	journal                   string
	pf                        *cmdPF
	cleaned, cleared, flushed int
}

func newUnblockScene(t *testing.T) *unblockScene {
	t.Helper()
	plat, lay := windowsSeams(t)
	if err := os.MkdirAll(lay.State, 0o700); err != nil {
		t.Fatal(err)
	}
	sc := &unblockScene{plat: plat, journal: filepath.Join(lay.State, "tun.json"), pf: &cmdPF{rules: "v4 1 block"}}
	if err := os.WriteFile(sc.journal, []byte(`{"Phase":"active"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeTUN(t, sc.pf, nil)
	tunCleanRoutes = func() func() error {
		return func() error { sc.cleaned++; plat.events = append(plat.events, "routes"); return nil }
	}
	tunClearDevice = func() func() error {
		return func() error { sc.cleared++; plat.events = append(plat.events, "device"); return nil }
	}
	oldFlush := flushDNSCache
	t.Cleanup(func() { flushDNSCache = oldFlush })
	flushDNSCache = func() error { sc.flushed++; return nil }
	return sc
}

// untouched fails unless no cleanup step ran and the journal is where it was.
func (sc *unblockScene) untouched(t *testing.T, out string) {
	t.Helper()
	if sc.pf.flushed() != 0 || sc.cleaned != 0 || sc.cleared != 0 || sc.flushed != 0 {
		t.Fatalf("changed with the broker possibly running: flushes %d routes %d devices %d dns %d\n%s",
			sc.pf.flushed(), sc.cleaned, sc.cleared, sc.flushed, out)
	}
	if _, err := os.Stat(sc.journal); err != nil {
		t.Fatalf("journal set aside under a possibly running service: %v", err)
	}
}

// cleaned fails unless every cleanup step ran once and the journal was set aside.
func (sc *unblockScene) cleanedUp(t *testing.T, out string) {
	t.Helper()
	if sc.pf.flushed() != 1 || sc.cleaned != 1 || sc.cleared != 1 || sc.flushed != 1 {
		t.Fatalf("flushes %d routes %d devices %d dns %d\n%s", sc.pf.flushed(), sc.cleaned, sc.cleared, sc.flushed, out)
	}
	if moved, _ := filepath.Glob(sc.journal + ".corrupt-*"); len(moved) != 1 {
		t.Fatalf("the journal was not set aside:\n%s", out)
	}
}

// The SCM cannot stop the service (reviews H2, F6 1): its restart after a
// failure is taken away first, its process is ended, and only once the SCM
// reports it stopped are the filters, the journal and the routes touched;
// the restart actions are put back last, on every path, the service left
// stopped. A process that cannot be ended leaves everything as it was, since
// a broker still running would load the filter again from its journal.
func TestUnblockEndsAServiceThatWillNotStop(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stopErr error
		killErr error
	}{
		{"stop times out, kill ends it", errors.New("the service did not stop within 30s"), nil},
		{"stop refused, kill ends it", errors.New("The service cannot accept control messages at this time."), nil},
		{"kill fails", errors.New("the service did not stop within 30s"), errors.New("Access is denied.")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := newUnblockScene(t)
			plat := sc.plat
			plat.running, plat.pid, plat.stopErr, plat.killErr = true, 4242, tc.stopErr, tc.killErr
			restoredAfterCleanup := false
			plat.onRestore = func() {
				_, err := os.Stat(sc.journal)
				restoredAfterCleanup = sc.pf.flushed() == 1 && os.IsNotExist(err) && sc.cleaned == 1 && sc.cleared == 1 && sc.flushed == 1
			}
			var out strings.Builder
			err := run([]string{"unblock"}, &out, &out)
			if plat.kills != 1 {
				t.Fatalf("kills %d\n%s", plat.kills, out.String())
			}
			if plat.held {
				t.Fatalf("the restart actions were not put back: %v", plat.events)
			}
			if tc.killErr == nil {
				if err != nil {
					t.Fatalf("%v\n%s", err, out.String())
				}
				sc.cleanedUp(t, out.String())
				if want := "hold stop end routes device restore"; strings.Join(plat.events, " ") != want || !restoredAfterCleanup {
					t.Fatalf("order %v, want %s (restored after cleanup: %v)", plat.events, want, restoredAfterCleanup)
				}
				for _, want := range []string{"ended the service's process 4242 (" + fakeProgram + ")",
					"the service is stopped: it starts again at the next boot, or with `noctis service install`"} {
					if !strings.Contains(out.String(), want) {
						t.Fatalf("out is missing %q:\n%s", want, out.String())
					}
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "Access is denied.") || !strings.Contains(err.Error(), "nothing was changed") ||
				!strings.Contains(err.Error(), "taskkill") {
				t.Fatalf("%v\n%s", err, out.String())
			}
			sc.untouched(t, out.String())
			if want := "hold stop end restore"; strings.Join(plat.events, " ") != want {
				t.Fatalf("order %v, want %s", plat.events, want)
			}
		})
	}
}

// Without positive evidence that the SCM's process is the broker (review F6
// 6), unblock ends nothing and changes nothing; the restart actions are put
// back all the same.
func TestUnblockEndsOnlyTheServicesOwnProcess(t *testing.T) {
	stopErr := errors.New("the service did not stop within 30s")
	for _, tc := range []struct {
		name  string
		setup func(*fakeWinPlatform)
		want  string // in the error
		kills int
	}{
		{"stop pending with no pid", func(p *fakeWinPlatform) { p.state, p.pid = svcStopPending, 0 }, "no process id", 0},
		{"another binary under the pid", func(p *fakeWinPlatform) { p.image = `C:\Users\u\Downloads\noctis-broker.exe` }, `C:\Users\u\Downloads\noctis-broker.exe`, 0},
		{"the pid is this process", func(p *fakeWinPlatform) { p.pid = os.Getpid() }, "this process", 0},
		{"no recorded binary", func(p *fakeWinPlatform) { p.program = " " }, "binary", 0},
		{"restarts cannot be taken away", func(p *fakeWinPlatform) { p.holdErr = errors.New("ChangeServiceConfig2: Access is denied.") }, "restart", 0},
		{"never reported stopped", func(p *fakeWinPlatform) { p.stuck = true }, "does not report the service stopped", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := newUnblockScene(t)
			plat := sc.plat
			plat.running, plat.pid, plat.stopErr = true, 4242, stopErr
			tc.setup(plat)
			var out strings.Builder
			err := run([]string{"unblock"}, &out, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was changed") {
				t.Fatalf("%v, want %q\n%s", err, tc.want, out.String())
			}
			if plat.kills != tc.kills {
				t.Fatalf("kills %d, want %d", plat.kills, tc.kills)
			}
			sc.untouched(t, out.String())
			if plat.held {
				t.Fatalf("the restart actions were not put back: %v", plat.events)
			}
		})
	}
}

// Stopped is the one state whose missing process id is evidence: a service
// the SCM reports stopped after a failed stop is cleaned up without a kill.
// A process image the SCM's binary names in another spelling is the broker.
func TestUnblockAfterAFailedStop(t *testing.T) {
	sc := newUnblockScene(t)
	plat := sc.plat
	plat.running, plat.pid, plat.stopErr = true, 4242, errors.New("the service did not stop within 30s")
	plat.onStop = nil
	stop := plat.stopErr
	var out strings.Builder
	// It stops on its own between the failed stop and the look at it.
	oldRec := serviceRecord
	serviceRecord = func() (svcRecord, error) { plat.running = false; return oldRec() }
	if err := run([]string{"unblock"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if plat.kills != 0 || !strings.Contains(out.String(), "the service has stopped after all") {
		t.Fatalf("kills %d\n%s", plat.kills, out.String())
	}
	sc.cleanedUp(t, out.String())

	sc = newUnblockScene(t)
	plat = sc.plat
	plat.running, plat.pid, plat.stopErr = true, 4242, stop
	plat.image = `\\?\C:\PROGRAM FILES\Noctis\1.7.0-ba7816bf8f01-0123abcd\noctis-broker.exe`
	out.Reset()
	if err := run([]string{"unblock"}, &out, &out); err != nil || plat.kills != 1 {
		t.Fatalf("%v, kills %d\n%s", err, plat.kills, out.String())
	}
	sc.cleanedUp(t, out.String())
}

// Putting the restart actions back can fail: the cleanup stands, and the
// failure is named.
func TestUnblockRestoreFailureIsNamed(t *testing.T) {
	sc := newUnblockScene(t)
	plat := sc.plat
	plat.running, plat.pid, plat.restoreErr = true, 4242, errors.New("ChangeServiceConfig2: The handle is invalid.")
	var out strings.Builder
	err := run([]string{"unblock"}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "putting back the service's restart after a failure") ||
		!strings.Contains(err.Error(), "The handle is invalid.") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	sc.cleanedUp(t, out.String())
	if strings.Join(plat.events, " ") != "hold stop routes device restore" {
		t.Fatalf("order %v", plat.events)
	}
}

func TestVerifyRestoredWindows(t *testing.T) {
	windowsSeams(t)
	pf := &cmdPF{}
	fakeTUN(t, pf, nil)
	oldIf, oldRoutes, oldDev := verifyIface, verifyRoutesOn, verifyCaptureDevice
	t.Cleanup(func() { verifyIface, verifyRoutesOn, verifyCaptureDevice = oldIf, oldRoutes, oldDev })
	verifyCaptureDevice = func() (string, error) { return "", nil }
	verifyIface = func(string) (*net.Interface, error) { return nil, errors.New("no such network interface") }
	verifyRoutesOn = func(int) (int, error) { t.Fatal("routes read with no adapter"); return 0, nil }
	if err := verifyRestored(); err != nil {
		t.Fatal(err)
	}
	// Every leftover is named, each in its own words.
	pf.rules = "v4 1 block"
	verifyIface = func(name string) (*net.Interface, error) { return &net.Interface{Index: 17, Name: name}, nil }
	verifyRoutesOn = func(i int) (int, error) {
		if i != 17 {
			t.Errorf("routes of index %d", i)
		}
		return 2, nil
	}
	statEndpoint = func(string) (privileged.EndpointInfo, error) { return privileged.EndpointInfo{Pipe: true}, nil }
	verifyCaptureDevice = func() (string, error) { return `SWD\WINTUN\{A8A7794D-DE81-86D7-B27E-8A475009199B}`, nil }
	err := verifyRestored()
	for _, want := range []string{"WFP provider", "2 route(s) on the capture adapter noctis0", `pipe \\.\pipe\noctis-broker is still open`,
		`device SWD\WINTUN\{A8A7794D-DE81-86D7-B27E-8A475009199B} is still there`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	// An adapter left with no route on it is not a leftover.
	pf.rules = ""
	verifyCaptureDevice = func() (string, error) { return "", nil }
	verifyRoutesOn = func(int) (int, error) { return 0, nil }
	statEndpoint = func(string) (privileged.EndpointInfo, error) {
		return privileged.EndpointInfo{}, privileged.ErrNoBroker
	}
	if err := verifyRestored(); err != nil {
		t.Fatal(err)
	}
	statEndpoint = func(string) (privileged.EndpointInfo, error) {
		return privileged.EndpointInfo{}, errors.New("bad name")
	}
	if err := verifyRestored(); err == nil || !strings.Contains(err.Error(), "bad name") {
		t.Fatalf("an unreadable pipe passed: %v", err)
	}
	statEndpoint = func(string) (privileged.EndpointInfo, error) {
		return privileged.EndpointInfo{}, privileged.ErrNoBroker
	}
	verifyCaptureDevice = func() (string, error) { return "", errors.New("setupapi broke") }
	if err := verifyRestored(); err == nil || !strings.Contains(err.Error(), "setupapi broke") {
		t.Fatalf("an unreadable device passed: %v", err)
	}
}

// A broker the SCM does not run is found by its image name, leaving out this
// process and the service's own.
func TestUnmanagedOnWindows(t *testing.T) {
	plat, lay := windowsSeams(t)
	if pid, err := unmanaged(lay)(); pid != 0 || err != nil {
		t.Fatalf("no pipe: %d %v", pid, err)
	}
	plat.running, plat.pid = true, 4242
	brokerPIDs = func() ([]int, error) { return []int{os.Getpid(), 4242}, nil }
	if pid, err := unmanaged(lay)(); pid != 0 || err != nil {
		t.Fatalf("the service's own: %d %v", pid, err)
	}
	brokerPIDs = func() ([]int, error) { return []int{os.Getpid(), 4242, 77}, nil }
	if pid, _ := unmanaged(lay)(); pid != 77 {
		t.Fatalf("pid %d", pid)
	}
	brokerPIDs = func() ([]int, error) { return nil, errors.New("snapshot failed") }
	if _, err := unmanaged(lay)(); err == nil {
		t.Fatal("an unreadable process list read as none")
	}
}

// windowsUninstallSeams is an installed Windows service whose network comes
// back clean, and a drain that records when it is held and released.
func windowsUninstallSeams(t *testing.T) (*fakeWinPlatform, service.Layout, *[]string) {
	t.Helper()
	plat, lay := windowsSeams(t)
	fakeTUN(t, &cmdPF{}, nil)
	oldIf, oldDrain := verifyIface, brokerDrain
	t.Cleanup(func() { verifyIface, brokerDrain = oldIf, oldDrain })
	verifyIface = func(string) (*net.Interface, error) { return nil, errors.New("no such network interface") }
	_ = os.MkdirAll(lay.Libexec, 0o755)
	plat.def, plat.running = `"x" --endpoint \\.\pipe\noctis-broker`, true
	events := &[]string{}
	brokerDrain = func(string) (func(), error) {
		*events = append(*events, fmt.Sprintf("drain (stops %d)", plat.stops))
		return func() { *events = append(*events, fmt.Sprintf("undrain (stops %d)", plat.stops)) }, nil
	}
	return plat, lay, events
}

// Review H9: the idle check holds new leases off until the SCM has stopped
// the service, and lets go only afterwards.
func TestWindowsUninstallDrainsUntilTheServiceStops(t *testing.T) {
	plat, lay, events := windowsUninstallSeams(t)
	var out strings.Builder
	if err := run([]string{"uninstall"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := strings.Join(*events, ", "); got != "drain (stops 0), undrain (stops 1)" {
		t.Fatalf("events: %s", got)
	}
	if plat.removes != 1 {
		t.Fatal("the service stayed")
	}
	if _, err := os.Stat(lay.Libexec); !os.IsNotExist(err) {
		t.Fatalf("Libexec stayed: %v", err)
	}
}

// The broker answers and is doing something: a busy service, and --force is
// no advice for it.
func TestWindowsUninstallRefusesABusyBroker(t *testing.T) {
	plat, _, _ := windowsUninstallSeams(t)
	brokerDrain = func(string) (func(), error) {
		return nil, &privileged.Error{Code: privileged.CodeScopeBusy, Message: "a session or capture is still active"}
	}
	err := run([]string{"uninstall"}, io.Discard, io.Discard)
	if !errors.Is(err, service.ErrBusy) || !strings.Contains(err.Error(), "still active") || strings.Contains(err.Error(), "--force") {
		t.Fatalf("uninstall error = %v", err)
	}
	if plat.stops != 0 || plat.removes != 0 {
		t.Fatal("a busy service was stopped or removed")
	}
}

// A running service that cannot answer, or an SCM that cannot say whether it
// runs, is not an idle one: the uninstall refuses and names --force.
func TestWindowsUninstallRefusesAnInconclusiveCheck(t *testing.T) {
	plat, _, _ := windowsUninstallSeams(t)
	brokerDrain = func(string) (func(), error) { return nil, errors.New("pipe read failed") }
	err := run([]string{"uninstall"}, io.Discard, io.Discard)
	if !errors.Is(err, service.ErrBusy) || !strings.Contains(err.Error(), "pipe read failed") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("uninstall error = %v", err)
	}
	if plat.stops != 0 {
		t.Fatal("uninstall stopped a service it could not show to be idle")
	}
	brokerDrain = func(string) (func(), error) { t.Fatal("drained with an unknown service state"); return nil, nil }
	plat.queryErr = errors.New("OpenService: access denied")
	if err := run([]string{"uninstall"}, io.Discard, io.Discard); !errors.Is(err, service.ErrBusy) || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("uninstall error = %v", err)
	}
	// --force skips the check, and the uninstall goes ahead.
	plat.queryErr = nil
	var out strings.Builder
	if err := run([]string{"uninstall", "--force"}, &out, &out); err != nil || plat.removes != 1 {
		t.Fatalf("forced: %v (removes %d)\n%s", err, plat.removes, out.String())
	}
}

// A stopped service holds no lease: there is nothing to drain.
func TestWindowsUninstallOfAStoppedService(t *testing.T) {
	plat, _, events := windowsUninstallSeams(t)
	plat.running = false
	if err := run([]string{"uninstall"}, io.Discard, io.Discard); err != nil || len(*events) != 0 || plat.removes != 1 {
		t.Fatalf("%v, events %v", err, *events)
	}
}

// Run from the install directory, as the CLI does, the uninstaller moves its
// own file out and says it goes at the next restart.
func TestWindowsUninstallSaysWhatGoesAtRestart(t *testing.T) {
	_, lay, _ := windowsUninstallSeams(t)
	self := filepath.Join(lay.Libexec, "1.7.0-abc", "noctis-broker.exe")
	_ = os.MkdirAll(filepath.Dir(self), 0o755)
	_ = os.WriteFile(self, []byte("broker"), 0o755)
	selfPath = func() (string, error) { return self, nil }
	// The real scheduling would leave an entry in this machine's pending
	// renames at every run; TestRetireSelfWhileRunning checks the call itself.
	t.Cleanup(service.SetScheduleDeleteForTests(func(string) error { return nil }))
	var out strings.Builder
	err := run([]string{"uninstall"}, &out, &out)
	if err != nil || !strings.Contains(out.String(), ".pending-delete") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "next restart") {
		t.Fatalf("out = %s", out.String())
	}
}

// windowsUpgradeSeams is a service installed and running from an older
// build, and the arguments of an install of this one.
func windowsUpgradeSeams(t *testing.T) (*fakeWinPlatform, service.Layout, *[]string, []string) {
	t.Helper()
	plat, lay, events := windowsUninstallSeams(t)
	core := filepath.Join(t.TempDir(), "sing-box.exe")
	_ = os.WriteFile(core, []byte("core"), 0o755)
	args := []string{"install", "--version", "1.7.0", "--core", core, "--core-version", "1.13.13", "--owner", sidA}
	plat.def = `"C:\old\noctis-broker.exe" --endpoint \\.\pipe\noctis-broker --state ` + lay.State
	_ = os.MkdirAll(lay.State, 0o755)
	return plat, lay, events, args
}

// Review H1: an upgrade over a running service holds it idle with the same
// drain the uninstall uses, from the check until the SCM has stopped it.
func TestWindowsUpgradeDrainsUntilTheServiceStops(t *testing.T) {
	plat, _, events, args := windowsUpgradeSeams(t)
	var out strings.Builder
	if err := run(args, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := strings.Join(*events, ", "); got != "drain (stops 0), undrain (stops 1)" {
		t.Fatalf("events: %s", got)
	}
	if plat.stops != 1 || !plat.running || strings.Contains(plat.def, `C:\old`) {
		t.Fatalf("service %+v", plat)
	}
}

// A drain the broker refuses because it is busy stops the upgrade before
// anything changes; --force is no advice for it.
func TestWindowsUpgradeRefusedWhileBusy(t *testing.T) {
	plat, _, _, args := windowsUpgradeSeams(t)
	def := plat.def
	brokerDrain = func(string) (func(), error) {
		return nil, &privileged.Error{Code: privileged.CodeScopeBusy, Message: "a session or capture is still active"}
	}
	err := run(args, io.Discard, io.Discard)
	if !errors.Is(err, service.ErrBusy) || !strings.Contains(err.Error(), "still active") || strings.Contains(err.Error(), "--force") {
		t.Fatalf("err = %v", err)
	}
	if plat.stops != 0 || plat.def != def {
		t.Fatalf("a busy service was changed: %+v", plat)
	}
}

// A status the service cannot give, or an SCM that cannot say whether it
// runs, is busy (inconclusive), not idle; --force goes ahead.
func TestWindowsUpgradeInconclusiveIsBusy(t *testing.T) {
	plat, _, _, args := windowsUpgradeSeams(t)
	def := plat.def
	brokerDrain = func(string) (func(), error) { return nil, errors.New("pipe read failed") }
	err := run(args, io.Discard, io.Discard)
	if !errors.Is(err, service.ErrBusy) || !strings.Contains(err.Error(), "pipe read failed") ||
		!strings.Contains(err.Error(), "noctis service install --force") {
		t.Fatalf("err = %v", err)
	}
	plat.queryErr = errors.New("OpenService: access denied")
	if err := run(args, io.Discard, io.Discard); !errors.Is(err, service.ErrBusy) || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("err = %v", err)
	}
	if plat.stops != 0 || plat.def != def {
		t.Fatalf("an unknown service was changed: %+v", plat)
	}
	plat.queryErr = nil
	var out strings.Builder
	if err := run(append(args, "--force"), &out, &out); err != nil || plat.stops != 1 {
		t.Fatalf("forced: %v (stops %d)\n%s", err, plat.stops, out.String())
	}
}

// A broker too old for the drain is asked its status; a session it shows
// stops the upgrade, an error is inconclusive.
func TestWindowsUpgradeOverAnOldBroker(t *testing.T) {
	plat, _, _, args := windowsUpgradeSeams(t)
	brokerDrain = func(string) (func(), error) {
		return nil, &privileged.Error{Code: privileged.CodeUnknownOp, Message: "unknown operation service.drain"}
	}
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		return privileged.StatusInfo{Scopes: []privileged.ScopeStatus{{Scope: "system-proxy"}}}, nil
	}
	if err := run(args, io.Discard, io.Discard); !errors.Is(err, service.ErrBusy) || !strings.Contains(err.Error(), "system-proxy") {
		t.Fatalf("busy old broker: %v", err)
	}
	brokerStatus = func(string) (privileged.StatusInfo, error) { return privileged.StatusInfo{}, errors.New("no answer") }
	if err := run(args, io.Discard, io.Discard); !errors.Is(err, service.ErrBusy) || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("silent old broker: %v", err)
	}
	if plat.stops != 0 {
		t.Fatal("stopped")
	}
}

// An old broker that grants a capture after its status said idle and before
// the SCM stops it leaves the capture journal behind: the upgrade is undone
// and the old service started again on its old definition.
func TestWindowsUpgradeAbortsOnALeaseAfterTheCheck(t *testing.T) {
	plat, lay, _, args := windowsUpgradeSeams(t)
	def, starts := plat.def, plat.starts
	brokerDrain = func(string) (func(), error) {
		return nil, &privileged.Error{Code: privileged.CodeUnknownOp, Message: "unknown operation service.drain"}
	}
	src, _ := selfPath()
	build, _ := buildID(src)
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		if !plat.running {
			return privileged.StatusInfo{}, errors.New("no answer")
		}
		return privileged.StatusInfo{BrokerBuild: build}, nil
	}
	plat.onStop = func() {
		_ = os.WriteFile(filepath.Join(lay.State, "tun.json"), []byte(`{"Phase":"active"}`), 0o600)
	}
	err := run(args, io.Discard, io.Discard)
	if !errors.Is(err, service.ErrBusy) || !strings.Contains(err.Error(), "between the check and its stop") {
		t.Fatalf("err = %v", err)
	}
	if plat.def != def || !plat.running || plat.starts != starts+1 {
		t.Fatalf("not restarted on the old definition: %+v", plat)
	}
	// Nothing changed in the journals across the stop: the upgrade goes through.
	plat.onStop = nil
	if err := run(args, io.Discard, io.Discard); err != nil || strings.Contains(plat.def, `C:\old`) {
		t.Fatalf("quiet old broker: %v %+v", err, plat)
	}
}
