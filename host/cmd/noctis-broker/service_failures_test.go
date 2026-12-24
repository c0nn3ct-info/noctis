package main

import (
	"context"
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

func TestPrintNetworkd(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   service.Networkd
		want string // "" says nothing at all
	}{
		{"networkd is not running", service.Networkd{}, ""},
		{"kept as it was", service.Networkd{State: "kept", Path: "/p"}, ""},
		{"failed", service.Networkd{Path: "/p", Err: errors.New("read-only file system")},
			"warning: systemd-networkd may remove mode 3's routing rules when it restarts: read-only file system"},
		{"written, not restarted", service.Networkd{State: "written", Path: "/etc/x.conf"},
			"keeps mode 3's routing rules from its next start (/etc/x.conf)"},
		{"restarted", service.Networkd{State: "restarted", Path: "/etc/x.conf"},
			"keeps mode 3's routing rules now (/etc/x.conf); it was restarted to read that"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			printNetworkd(&out, tc.in)
			if tc.want == "" && out.Len() != 0 || !strings.Contains(out.String(), tc.want) {
				t.Errorf("said %q, want %q", out.String(), tc.want)
			}
		})
	}
}

// A layout or a service manager the OS has none of stops install and
// uninstall before they change anything.
func TestServiceStopsWithoutALayoutOrAPlatform(t *testing.T) {
	sys, _ := serviceSeams(t)
	oldPlat := servicePlatform
	t.Cleanup(func() { servicePlatform = oldPlat })
	args := []string{"install", "--version", "1.7.0", "--owner", "501", "--core", coreFile(t), "--core-version", "1.13.13"}
	noLayout := errors.New("no layout for this system")
	serviceLayout = func() (service.Layout, error) { return service.Layout{}, noLayout }
	if err := run(args, &strings.Builder{}, &strings.Builder{}); !errors.Is(err, noLayout) {
		t.Errorf("no layout: %v", err)
	}
	_, lay := serviceSeams(t)
	noPlat := errors.New("no service manager for this system")
	servicePlatform = func() (service.Platform, error) { return nil, noPlat }
	for _, sub := range []string{"install", "uninstall"} {
		if err := run(append([]string{sub}, args[1:]...), &strings.Builder{}, &strings.Builder{}); !errors.Is(err, noPlat) {
			t.Errorf("%s with no platform: %v", sub, err)
		}
	}
	if exists(lay.Plist) || len(sys.calls) != 0 {
		t.Error("something was done before the platform was known")
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// An uninstall leaves a journal directory that holds something unfinished, and says so.
func TestUninstallSaysItKeptTheState(t *testing.T) {
	_, lay := serviceSeams(t)
	fakeTUN(t, &cmdPF{}, nil)
	_ = os.MkdirAll(lay.Libexec, 0o755)
	_ = os.MkdirAll(lay.State, 0o700)
	_ = os.WriteFile(filepath.Join(lay.State, "unfinished"), []byte("x"), 0o600)
	var out strings.Builder
	if err := run([]string{"uninstall"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "kept "+lay.State+": it holds journals that are not finished") || !exists(lay.State) {
		t.Errorf("out = %q", out.String())
	}
}

// An uninstaller that cannot schedule its own deletion says what is left for a person.
func TestWindowsUninstallWarnsWhenTheDeleteCannotBeScheduled(t *testing.T) {
	_, lay, _ := windowsUninstallSeams(t)
	self := filepath.Join(lay.Libexec, "1.7.0-abc", "noctis-broker.exe")
	_ = os.MkdirAll(filepath.Dir(self), 0o755)
	_ = os.WriteFile(self, []byte("broker"), 0o755)
	selfPath = func() (string, error) { return self, nil }
	t.Cleanup(service.SetScheduleDeleteForTests(func(string) error { return errors.New("MoveFileEx: access denied") }))
	var out strings.Builder
	if err := run([]string{"uninstall"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"could not be scheduled (MoveFileEx: access denied)", "delete it once this program has exited"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("out is missing %q:\n%s", want, out.String())
		}
	}
}

// A refresh of the emergency unblock's copy that fails does not fail the
// install; it is said.
func TestWindowsInstallWarnsOfAnUnblockCopyThatWasNotRefreshed(t *testing.T) {
	_, lay := windowsSeams(t)
	// Something holds the copy's name, so the new one cannot replace it.
	_ = os.MkdirAll(filepath.Join(lay.Libexec, "noctis-broker"+lay.Exe, "keep"), 0o755)
	core := filepath.Join(t.TempDir(), "sing-box.exe")
	_ = os.WriteFile(core, []byte("core"), 0o755)
	var out strings.Builder
	if err := run([]string{"install", "--version", "1.7.0", "--core", core, "--core-version", "1.13.13", "--owner", sidA}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "warning: the emergency unblock's copy was not refreshed") ||
		!strings.Contains(out.String(), "installed ") {
		t.Errorf("out = %q", out.String())
	}
}

// stateArgsPlat reports the state directory the installed definition names.
type stateArgsPlat struct {
	*fakeWinPlatform
	state string
}

func (p stateArgsPlat) ReadArgs(service.System, service.Layout) (service.BrokerArgs, error) {
	return service.BrokerArgs{State: p.state}, nil
}

// An upgrade over a broker too old to be held compares its journals again
// after the stop: the directory the definition names, not the layout's.
func TestHoldOldWatchesTheDirectoryTheServiceRunsWith(t *testing.T) {
	plat, lay := windowsSeams(t)
	plat.running = true
	own := t.TempDir()
	brokerDrain = func(string) (func(), error) {
		return nil, &privileged.Error{Code: privileged.CodeUnknownOp, Message: "unknown operation service.drain"}
	}
	brokerStatus = func(string) (privileged.StatusInfo, error) { return privileged.StatusInfo{}, nil }
	h := &windowsHold{sub: "install", plat: stateArgsPlat{plat, own}, lay: lay}
	if who, err := h.hold(); who != "" || err != nil {
		t.Fatalf("hold = %q, %v", who, err)
	}
	if h.state != own {
		t.Fatalf("watching %q, want %q", h.state, own)
	}
	if err := h.recheck(); err != nil {
		t.Fatalf("nothing changed, yet: %v", err)
	}
	_ = os.WriteFile(filepath.Join(own, "tun.json"), []byte("{}"), 0o600)
	if err := h.recheck(); err == nil || !strings.Contains(err.Error(), "took on a session") {
		t.Fatalf("a journal written after the check: %v", err)
	}
	// A broker that was held has nothing to compare.
	if err := (&windowsHold{}).recheck(); err != nil {
		t.Errorf("an unheld check failed: %v", err)
	}
}

func TestReadyReportsAServiceThatDoesNotAnswer(t *testing.T) {
	serviceSeams(t)
	rootOwnedAt(t)
	brokerStatus = func(string) (privileged.StatusInfo, error) {
		return privileged.StatusInfo{}, errors.New("connection refused")
	}
	err := ready("/e")("b", 30*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "connection refused") || !strings.Contains(err.Error(), "build b") {
		t.Fatalf("ready = %v", err)
	}
}

// The recovery an uninstall runs says what it could not do.
func TestRecoverStateFailures(t *testing.T) {
	serviceSeams(t)
	t.Run("the filter cannot be flushed", func(t *testing.T) {
		pf := &cmdPF{rules: "block", flushErr: errors.New("pfctl: denied")}
		fakeTUN(t, pf, nil)
		dir := t.TempDir()
		err := recoverState(service.BrokerArgs{State: dir, Endpoint: filepath.Join(dir, "run", "b.sock")}, &strings.Builder{})
		if err == nil || !strings.Contains(err.Error(), "pfctl: denied") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a proxy journal cannot be read", func(t *testing.T) {
		fakeTUN(t, &cmdPF{}, nil)
		dir := t.TempDir()
		_ = os.MkdirAll(filepath.Join(dir, "journal"), 0o700)
		_ = os.WriteFile(filepath.Join(dir, "journal", "x.json"), []byte("{"), 0o600)
		err := recoverState(service.BrokerArgs{State: dir, Endpoint: filepath.Join(dir, "run", "b.sock")}, &strings.Builder{})
		if err == nil || !strings.Contains(err.Error(), "1 journal(s) could not be read") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestVerifyRestoredWindowsNamesUnreadableState(t *testing.T) {
	windowsSeams(t)
	fakeTUN(t, &cmdPF{}, nil)
	oldPF, oldIf, oldRoutes, oldDev := tunPF, verifyIface, verifyRoutesOn, verifyCaptureDevice
	t.Cleanup(func() { tunPF, verifyIface, verifyRoutesOn, verifyCaptureDevice = oldPF, oldIf, oldRoutes, oldDev })
	tunPF = func(string) tun.PF { return &rulesErrPF{} }
	verifyIface = func(name string) (*net.Interface, error) { return &net.Interface{Index: 17, Name: name}, nil }
	verifyRoutesOn = func(int) (int, error) { return 0, errors.New("GetIpForwardTable2 failed") }
	verifyCaptureDevice = func() (string, error) { return "", nil }
	err := verifyRestored()
	for _, want := range []string{"reading the WFP filters: pfctl failed", "reading the routes of noctis0: GetIpForwardTable2 failed"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

func TestVerifyRestoredLinuxRefusesUnparsableRules(t *testing.T) {
	serviceSeams(t)
	oldOS, oldPF, oldIP := serviceGOOS, tunPF, verifyIPRules
	t.Cleanup(func() { serviceGOOS, tunPF, verifyIPRules = oldOS, oldPF, oldIP })
	serviceGOOS = "linux"
	tunPF = func(string) tun.PF {
		return &rulesFakePF{err: errors.New("nft: Error: No such file or directory")}
	}
	verifyIPRules = func(string) ([]byte, error) { return []byte("<html>"), nil }
	if err := verifyRestored(); err == nil || !strings.Contains(err.Error(), "ip -4 rule show") {
		t.Fatalf("rules nobody could read passed: %v", err)
	}
}

// seqRecord answers serviceRecord from a list, one answer per call.
func seqRecord(t *testing.T, answers ...func() (svcRecord, error)) {
	t.Helper()
	old := serviceRecord
	t.Cleanup(func() { serviceRecord = old })
	i := 0
	serviceRecord = func() (svcRecord, error) {
		if i >= len(answers) {
			t.Fatalf("the SCM was asked %d times", i+1)
		}
		i++
		return answers[i-1]()
	}
}

func rec(r svcRecord) func() (svcRecord, error) { return func() (svcRecord, error) { return r, nil } }

type stubProc struct {
	image    string
	imageErr error
	ended    int
}

func (p *stubProc) Image() (string, error)  { return p.image, p.imageErr }
func (p *stubProc) End(time.Duration) error { p.ended++; return nil }
func (p *stubProc) Close() error            { return nil }

// A process is ended only on positive evidence that it is the service's; every
// other answer is an error, and nothing was ended.
func TestEndServiceRefusals(t *testing.T) {
	const prog = `C:\Program Files\Noctis\noctis-broker.exe`
	running := svcRecord{State: svcRunning, PID: 4242, Program: prog}
	oldOpen := openProcess
	t.Cleanup(func() { openProcess = oldOpen })
	proc := &stubProc{image: prog}
	openProcess = func(int) (svcProcess, error) { return proc, nil }
	boom := errors.New("access denied")
	for _, tc := range []struct {
		name    string
		records []func() (svcRecord, error)
		prep    func()
		want    string // in the error; "" with wantOut means it is not one
		wantOut string
	}{
		{"the SCM cannot be asked", []func() (svcRecord, error){func() (svcRecord, error) { return svcRecord{}, boom }},
			nil, "asking the SCM for the service's process: access denied", ""},
		{"it has stopped", []func() (svcRecord, error){rec(svcRecord{State: svcStopped})}, nil, "", "stopped after all"},
		{"no process id", []func() (svcRecord, error){rec(svcRecord{State: svcStopPending})}, nil, "state 3 with no process id", ""},
		{"this process", []func() (svcRecord, error){rec(svcRecord{State: svcRunning, PID: uint32(os.Getpid()), Program: prog})}, nil, "this process", ""},
		{"no program to compare", []func() (svcRecord, error){rec(svcRecord{State: svcRunning, PID: 4242, Program: " "})}, nil, "names no binary", ""},
		{"the process cannot be opened", []func() (svcRecord, error){rec(running)},
			func() { openProcess = func(int) (svcProcess, error) { return nil, boom } }, "opening the service's process 4242: access denied", ""},
		{"its image cannot be read", []func() (svcRecord, error){rec(running)},
			func() { proc.imageErr = boom }, "reading the image of process 4242: access denied", ""},
		{"another program", []func() (svcRecord, error){rec(running)},
			func() { proc.image = `C:\Windows\notepad.exe` }, `process 4242 is C:\Windows\notepad.exe, not the service's`, ""},
		{"the SCM cannot be asked again", []func() (svcRecord, error){rec(running), func() (svcRecord, error) { return svcRecord{}, boom }},
			nil, "asking the SCM for the service's process again: access denied", ""},
		{"it stopped while the process was held", []func() (svcRecord, error){rec(running), rec(svcRecord{State: svcStopped})},
			nil, "", "stopped after all"},
		{"the SCM names another process", []func() (svcRecord, error){rec(running), rec(svcRecord{State: svcRunning, PID: 7})},
			nil, "named process 4242, then 7", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc.image, proc.imageErr, proc.ended = prog, nil, 0
			openProcess = func(int) (svcProcess, error) { return proc, nil }
			if tc.prep != nil {
				tc.prep()
			}
			seqRecord(t, tc.records...)
			var out strings.Builder
			err := endService(&out)
			switch {
			case tc.want != "":
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err = %v, want %q", err, tc.want)
				}
			case err != nil || !strings.Contains(out.String(), tc.wantOut):
				t.Fatalf("err = %v, out = %q, want %q", err, out.String(), tc.wantOut)
			}
			if proc.ended != 0 {
				t.Error("a process was ended without proof")
			}
		})
	}
}

// What unblock does when it cannot even find out where the service is.
func TestUnblockWithoutALayoutOrAPlatform(t *testing.T) {
	t.Run("no layout: the journal is kept, the rest goes on", func(t *testing.T) {
		sc := newUnblockScene(t)
		noLayout := errors.New("no layout")
		serviceLayout = func() (service.Layout, error) { return service.Layout{}, noLayout }
		var out strings.Builder
		err := run([]string{"unblock"}, &out, &out)
		if !errors.Is(err, noLayout) || !strings.Contains(out.String(), "kept the capture journal: its directory is unknown") {
			t.Fatalf("%v\n%s", err, out.String())
		}
		if sc.pf.flushed() != 1 || sc.flushed != 1 {
			t.Errorf("the filter was not removed (%d) or the DNS cache not flushed (%d)", sc.pf.flushed(), sc.flushed)
		}
		if _, err := os.Stat(sc.journal); err != nil {
			t.Errorf("the journal was set aside: %v", err)
		}
	})
	t.Run("no service manager: the service may still run", func(t *testing.T) {
		sc := newUnblockScene(t)
		noPlat := errors.New("no service manager")
		servicePlatform = func() (service.Platform, error) { return nil, noPlat }
		var out strings.Builder
		err := run([]string{"unblock"}, &out, &out)
		if !errors.Is(err, noPlat) || !strings.Contains(out.String(), "kept the capture journal: the service may still be running") {
			t.Fatalf("%v\n%s", err, out.String())
		}
		if _, err := os.Stat(sc.journal); err != nil {
			t.Errorf("the journal was set aside under a service that may run: %v", err)
		}
	})
	t.Run("a flag that does not exist", func(t *testing.T) {
		newUnblockScene(t)
		if err := run([]string{"unblock", "--force"}, &strings.Builder{}, &strings.Builder{}); err == nil {
			t.Fatal("an unknown flag was accepted")
		}
	})
}

// The journal is set aside in the directory the installed definition names,
// and a directory that cannot be set aside in is reported.
func TestUnblockSetsAsideTheJournalOfTheInstalledState(t *testing.T) {
	sc := newUnblockScene(t)
	own := t.TempDir()
	journal := filepath.Join(own, "tun.json")
	_ = os.WriteFile(journal, []byte(`{"Phase":"active"}`), 0o600)
	plat := stateArgsPlat{sc.plat, own}
	servicePlatform = func() (service.Platform, error) { return plat, nil }
	var out strings.Builder
	if err := run([]string{"unblock"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if moved, _ := filepath.Glob(journal + ".corrupt-*"); len(moved) != 1 || exists(journal) {
		t.Errorf("the journal in %s was not set aside:\n%s", own, out.String())
	}
	if _, err := os.Stat(sc.journal); err != nil {
		t.Errorf("the layout's journal was touched: %v", err)
	}

	// A state directory that is a file has no journal to set aside in. Windows
	// answers that with "path not found", the same as for no journal at all.
	if runtime.GOOS == "windows" {
		return
	}
	file := filepath.Join(t.TempDir(), "state")
	_ = os.WriteFile(file, nil, 0o600)
	servicePlatform = func() (service.Platform, error) { return stateArgsPlat{sc.plat, file}, nil }
	out.Reset()
	err := run([]string{"unblock"}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "setting aside the capture journal") {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

// A step that fails is named and the next ones still run.
func TestUnblockGoesOnPastACleanupThatFails(t *testing.T) {
	sc := newUnblockScene(t)
	tunCleanRoutes = func() func() error { return func() error { return errors.New("route delete: denied") } }
	oldFlush := flushDNSCache
	t.Cleanup(func() { flushDNSCache = oldFlush })
	flushDNSCache = func() error { return errors.New("ipconfig: not found") }
	var out strings.Builder
	err := run([]string{"unblock"}, &out, &out)
	for _, want := range []string{"removing the routes of noctis0: route delete: denied", "flushing the DNS cache: ipconfig: not found"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	if sc.pf.flushed() != 1 || sc.cleared != 1 {
		t.Errorf("later steps did not run: filter %d, device %d", sc.pf.flushed(), sc.cleared)
	}
}

// main hands a process the SCM started to the service runner, and reports its failure.
func TestMainRunsUnderTheSCM(t *testing.T) {
	oldArgs, oldExit, oldAs, oldRun := os.Args, exit, asService, runAsService
	t.Cleanup(func() { os.Args, exit, asService, runAsService = oldArgs, oldExit, oldAs, oldRun })
	os.Args = []string{"noctis-broker", "--from-scm"}
	code, got := 0, []string(nil)
	exit = func(c int) { code = c }
	asService = func() bool { return true }
	runAsService = func(args []string) error { got = args; return nil }
	main()
	if code != 0 || len(got) != 1 || got[0] != "--from-scm" {
		t.Fatalf("code %d, args %q", code, got)
	}
	runAsService = func([]string) error { return errors.New("the SCM refused") }
	main()
	if code != 1 {
		t.Errorf("a failed service exited %d", code)
	}
}

// Where mode 3 has no gateway group (Windows), --check says the core alone.
func TestCheckModeOnWindowsNamesTheCore(t *testing.T) {
	pinWindowsBroker(t)
	rootOwned(t)
	dir := socketDir(t)
	core := "/opt/sing-box"
	var out strings.Builder
	args := []string{"--check", "--owner", sidA, "--state", dir, "--endpoint", filepath.Join(dir, "b.sock"),
		"--capture-core", core, "--capture-digest", digest}
	if err := run(args, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "mode 3 core "+core) || strings.Contains(out.String(), "gid") {
		t.Errorf("out = %q", out.String())
	}
}

// A boot that already had a network is in the log from the first line.
func TestServeSaysWhatTheBootLeftOpen(t *testing.T) {
	withBoot(t, "linux", "starting", map[string]string{"/proc/net/route": routeHeader +
		"eth0\t00000000\t019D68AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"})
	dir := socketDir(t)
	l, err := privileged.Listen(filepath.Join(dir, "broker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	out := &syncBuilder{}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, dir, uidOwners(0), tunFlags{}, out) }()
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(out.String(), "listening on") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	<-done
	if !strings.Contains(out.String(), "boot: the network was already up when the broker started (eth0 had a default route)") {
		t.Errorf("out:\n%s", out.String())
	}
}

// A retry that finds nothing left to restore ends the loop without the
// "recovered on retry" line, which is for a restore that had work to do.
func TestRetryRecoveryWithNothingPending(t *testing.T) {
	fake := &fakeRetrier{answers: []func() (bool, error){func() (bool, error) { return false, nil }}}
	var out strings.Builder
	count := 0
	retryRecovery(context.Background(), fake, &out, func() { count++ }, time.Millisecond)
	if count != 1 || strings.Contains(out.String(), "recovered on retry") || fake.calls != 1 {
		t.Errorf("called %d times, tried %d, log %q", count, fake.calls, out.String())
	}
}

func TestRetryListenerReportsWhetherItIsStillWaiting(t *testing.T) {
	r := &retryListener{ready: make(chan struct{}), closed: make(chan struct{})}
	if !r.waiting() {
		t.Error("a listener that never opened is not waiting")
	}
	close(r.ready)
	if r.waiting() {
		t.Error("an open listener is still waiting")
	}
}
