package service

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeSCM is an SCM holding at most the one service, and what was done to it.
type fakeSCM struct {
	svc        *fakeService
	created    int
	updated    int
	connectErr error
	createErr  error
	// stopPolls is how many status reads a stop takes; -1 never stops.
	stopPolls int
	startErr  error
	starts    int
	stops     int
}

type fakeService struct {
	m        *fakeSCM
	cfg      winServiceConfig
	recovery *winRecovery
	state    uint32
	pid      uint32
	left     int
	deleted  bool
}

func (m *fakeSCM) connect() (scmConn, error) {
	if m.connectErr != nil {
		return nil, m.connectErr
	}
	return m, nil
}

func (m *fakeSCM) Close() error { return nil }

func (m *fakeSCM) Open(string) (scmService, error) {
	if m.svc == nil || m.svc.deleted {
		return nil, errServiceMissing
	}
	return m.svc, nil
}

func (m *fakeSCM) Create(_ string, c winServiceConfig) (scmService, error) {
	if m.createErr != nil {
		return nil, m.createErr
	}
	m.created++
	m.svc = &fakeService{m: m, cfg: c, state: stateStopped}
	return m.svc, nil
}

func (s *fakeService) Close() error                      { return nil }
func (s *fakeService) Config() (winServiceConfig, error) { return s.cfg, nil }
func (s *fakeService) Update(c winServiceConfig) error {
	s.m.updated++
	s.cfg = c
	return nil
}
func (s *fakeService) SetRecovery(r winRecovery) error { s.recovery = &r; return nil }
func (s *fakeService) Delete() error                   { s.deleted = true; return nil }

func (s *fakeService) Start() error {
	if s.m.startErr != nil {
		return s.m.startErr
	}
	if s.state == stateRunning {
		return errAlreadyRunning
	}
	s.m.starts++
	s.state, s.pid = stateRunning, 4242
	return nil
}

func (s *fakeService) Stop() error {
	if s.state == stateStopped {
		return errNotActive
	}
	if s.state == stateStartPending {
		if s.left > 0 {
			s.left--
			return errNotReady
		}
		s.state = stateRunning
	}
	s.m.stops++
	s.state, s.left = stateStopPending, s.m.stopPolls
	return nil
}

func (s *fakeService) Status() (uint32, uint32, error) {
	if s.state == stateStopPending && s.left >= 0 {
		if s.left == 0 {
			s.state, s.pid = stateStopped, 0
		} else {
			s.left--
		}
	}
	return s.state, s.pid, nil
}

func winPlatform(m *fakeSCM) WindowsPlatform { return WindowsPlatform{connect: m.connect} }

func fastWaits(t *testing.T) {
	t.Helper()
	oldExit, oldPoll := waitExit, pollEvery
	t.Cleanup(func() { waitExit, pollEvery = oldExit, oldPoll })
	waitExit, pollEvery = 100*time.Millisecond, time.Millisecond
}

const testLine = `"C:\Program Files\Noctis\1.7.0-b\noctis-broker.exe" --endpoint \\.\pipe\noctis-broker --owner S-1-5-21-1-2-3-1001`

func TestWindowsPlatformCreatesTheService(t *testing.T) {
	m := &fakeSCM{}
	if err := winPlatform(m).PlaceDefinition(nil, Layout{}, testLine); err != nil {
		t.Fatal(err)
	}
	if m.created != 1 || m.updated != 0 {
		t.Fatalf("created %d updated %d", m.created, m.updated)
	}
	want := winServiceConfig{CommandLine: testLine, DisplayName: "Noctis privileged component", Description: serviceDescription,
		StartType: 2, ErrorControl: 1, Account: "LocalSystem", Dependencies: []string{"BFE"}, SidType: 1}
	if !reflect.DeepEqual(m.svc.cfg, want) {
		t.Fatalf("config = %+v", m.svc.cfg)
	}
	r := m.svc.recovery
	if r == nil || !reflect.DeepEqual(r.Restarts, []time.Duration{2 * time.Second, 2 * time.Second, 2 * time.Second}) ||
		r.ResetPeriod != 24*time.Hour || !r.OnNonCrashFailures {
		t.Fatalf("recovery = %+v", r)
	}
}

func TestWindowsPlatformUpdatesAnExistingService(t *testing.T) {
	m := &fakeSCM{}
	m.svc = &fakeService{m: m, cfg: winServiceConfig{CommandLine: "old.exe", StartType: 3, DelayedAutoStart: true}, state: stateRunning}
	if err := winPlatform(m).PlaceDefinition(nil, Layout{}, testLine); err != nil {
		t.Fatal(err)
	}
	if m.created != 0 || m.updated != 1 || m.svc.cfg.CommandLine != testLine || m.svc.cfg.StartType != startAutomatic ||
		m.svc.cfg.DelayedAutoStart || m.svc.recovery == nil {
		t.Fatalf("created %d updated %d svc %+v", m.created, m.updated, m.svc)
	}
	// A line ReadArgs could not read back is never stored.
	if err := winPlatform(m).PlaceDefinition(nil, Layout{}, `"C:\open.exe --x`); err == nil || m.updated != 1 {
		t.Fatalf("an unterminated line: %v (updates %d)", err, m.updated)
	}
	m.connectErr = errors.New("Access is denied.")
	if err := winPlatform(m).PlaceDefinition(nil, Layout{}, testLine); err == nil {
		t.Fatal("no SCM, no error")
	}
}

func TestWindowsPlatformLoadedMeansRunning(t *testing.T) {
	m := &fakeSCM{}
	p := winPlatform(m)
	if p.Loaded(nil) || p.Defined(nil) {
		t.Fatal("a missing service is loaded")
	}
	m.svc = &fakeService{m: m, state: stateStopped}
	if p.Loaded(nil) || !p.Defined(nil) {
		t.Fatal("a stopped service: loaded, or not defined")
	}
	for _, st := range []uint32{stateRunning, stateStartPending, stateStopPending} {
		m.svc.state, m.svc.left = st, -1
		if !p.Loaded(nil) {
			t.Errorf("state %d is not loaded", st)
		}
	}
}

func TestWindowsPlatformStopWaits(t *testing.T) {
	fastWaits(t)
	m := &fakeSCM{stopPolls: 3}
	m.svc = &fakeService{m: m, state: stateRunning}
	p := winPlatform(m)
	if err := p.Stop(nil); err != nil || m.svc.state != stateStopped {
		t.Fatalf("%v, state %d", err, m.svc.state)
	}
	// Stopped already: nothing to wait for.
	if err := p.Stop(nil); err != nil || m.stops != 1 {
		t.Fatalf("%v, stops %d", err, m.stops)
	}
	m.svc.state, m.stopPolls = stateRunning, -1
	var late errStopTimeout
	if err := p.Stop(nil); !errors.As(err, &late) {
		t.Fatalf("a service that stays: %v", err)
	}
}

// A service still starting refuses the stop control for a while; the stop is
// sent again until it is taken, and gives up at the wait's end.
func TestWindowsPlatformStopsAServiceStillStarting(t *testing.T) {
	fastWaits(t)
	m := &fakeSCM{stopPolls: 1}
	m.svc = &fakeService{m: m, state: stateStartPending, left: 3}
	p := winPlatform(m)
	if err := p.Stop(nil); err != nil || m.svc.state != stateStopped || m.stops != 1 {
		t.Fatalf("%v, state %d, stops %d", err, m.svc.state, m.stops)
	}
	m.svc.state, m.svc.left = stateStartPending, 1<<30
	if err := p.Stop(nil); !errors.Is(err, errNotReady) {
		t.Fatalf("a service that never takes the stop: %v", err)
	}
}

func TestWindowsPlatformStartAndRestart(t *testing.T) {
	fastWaits(t)
	m := &fakeSCM{}
	m.svc = &fakeService{m: m, state: stateStopped}
	p := winPlatform(m)
	if err := p.Start(nil, Layout{}); err != nil || m.svc.state != stateRunning {
		t.Fatalf("%v", err)
	}
	if err := p.Start(nil, Layout{}); err != nil {
		t.Fatalf("starting a running service: %v", err)
	}
	if pid, err := p.PID(nil); err != nil || pid != 4242 {
		t.Fatalf("pid %d %v", pid, err)
	}
	if err := p.Restart(nil); err != nil || m.stops != 1 || m.starts != 2 || m.svc.state != stateRunning {
		t.Fatalf("restart: %v, stops %d starts %d", err, m.stops, m.starts)
	}
	m.startErr = errors.New("The service did not respond")
	if err := p.Start(nil, Layout{}); err == nil || !strings.Contains(err.Error(), "did not respond") {
		t.Fatalf("%v", err)
	}
}

func TestWindowsPlatformReadArgs(t *testing.T) {
	want := BrokerArgs{Program: `C:\Program Files\Noctis\1.7.0-b-c\noctis-broker.exe`, Endpoint: `\\.\pipe\noctis-broker`,
		State: `C:\ProgramData\Noctis`, Owners: []string{"S-1-5-21-1-2-3-1001", "S-1-5-21-1-2-3-1002"},
		Core: `C:\Program Files\Noctis\1.7.0-b-c\sing-box.exe`, Digest: strings.Repeat("ab", 32)}
	line := WindowsCommandLine([]string{want.Program, "--endpoint", want.Endpoint, "--state", want.State,
		"--owner", want.Owners[0], "--owner", want.Owners[1], "--capture-core", want.Core, "--capture-digest", want.Digest})
	m := &fakeSCM{}
	m.svc = &fakeService{m: m, cfg: winServiceConfig{CommandLine: line}}
	got, err := winPlatform(m).ReadArgs(nil, Layout{})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
	if text, err := winPlatform(m).Definition(nil); err != nil || text != line {
		t.Fatalf("definition %q %v", text, err)
	}
	m.svc = nil
	if _, err := winPlatform(m).ReadArgs(nil, Layout{}); !errors.Is(err, errServiceMissing) {
		t.Fatalf("no service: %v", err)
	}
}

func TestWindowsPlatformRemovesTheService(t *testing.T) {
	m := &fakeSCM{}
	m.svc = &fakeService{m: m}
	p := winPlatform(m)
	if what, err := p.RemoveDefinition(nil); err != nil || what != "service noctis-broker" || !m.svc.deleted {
		t.Fatalf("%q %v", what, err)
	}
	if what, err := p.RemoveDefinition(nil); err != nil || what != "" {
		t.Fatalf("again: %q %v", what, err)
	}
	if pid, err := p.PID(nil); err != nil || pid != 0 {
		t.Fatalf("pid of none: %d %v", pid, err)
	}
}

// No gateway identity exists on Windows, so none is made or ever deleted.
func TestWindowsPlatformHasNoAccount(t *testing.T) {
	p := WindowsPlatform{}
	if a, err := p.EnsureAccount(nil); err != nil || a != (Account{}) {
		t.Fatalf("%+v %v", a, err)
	}
	if !p.AccountInUse(nil) || p.DeleteAccount(nil) != nil {
		t.Fatal("account calls drifted")
	}
	if got, err := PlatformFor("windows"); err != nil {
		t.Fatal(err)
	} else if _, ok := got.(WindowsPlatform); !ok {
		t.Fatalf("PlatformFor = %v %v", got, err)
	}
}

func TestWindowsLayoutPaths(t *testing.T) {
	t.Setenv("ProgramFiles", `D:\PF`)
	t.Setenv("ProgramData", `E:\PD`)
	want := Layout{Libexec: `D:\PF\Noctis`, Receipt: `D:\PF\Noctis\install.json`, State: `E:\PD\Noctis`,
		Endpoint: `\\.\pipe\noctis-broker`, Exe: ".exe", MoveAside: true}
	if l := WindowsLayout(""); l != want {
		t.Fatalf("layout = %+v", l)
	}
	t.Setenv("ProgramFiles", "")
	t.Setenv("ProgramData", "")
	l, err := LayoutFor("windows", "")
	if err != nil || l.Libexec != `C:\Program Files\Noctis` || l.State != `C:\ProgramData\Noctis` || l.Plist != "" || l.Newsyslog != "" || l.NetworkdDropIn != "" {
		t.Fatalf("defaults = %+v %v", l, err)
	}
	root := t.TempDir()
	r := WindowsLayout(root)
	if r.Root != root || r.Libexec != filepath.Join(root, "Program Files", "Noctis") || r.State != filepath.Join(root, "ProgramData", "Noctis") ||
		r.Receipt != filepath.Join(r.Libexec, "install.json") || r.Endpoint != `\\.\pipe\noctis-broker` {
		t.Fatalf("rooted = %+v", r)
	}
	if r.BrokerIn("v") != filepath.Join("v", "noctis-broker.exe") || r.CoreIn("v") != filepath.Join("v", "sing-box.exe") {
		t.Fatal("executable names")
	}
	if d := DarwinLayout(""); d.BrokerIn("v") != filepath.Join("v", "noctis-broker") || d.MoveAside {
		t.Fatal("darwin's executables gained a suffix")
	}
}

// The emergency unblock is the copy at a stable path, quoted for the spaces in it.
func TestUnblockCommandForWindows(t *testing.T) {
	t.Setenv("ProgramFiles", "")
	if got := UnblockCommandFor("windows"); got != `"C:\Program Files\Noctis\noctis-broker.exe" unblock` {
		t.Fatalf("%s", got)
	}
	t.Setenv("ProgramFiles", `D:\Apps`)
	if got := UnblockCommandFor("windows"); got != `"D:\Apps\Noctis\noctis-broker.exe" unblock` {
		t.Fatalf("%s", got)
	}
	if UnblockCommandFor("plan9") != "" {
		t.Fatal("an unknown system has a command")
	}
}

// winMachine installs into a scratch Windows layout over a fake SCM.
type winMachine struct {
	lay          Layout
	scm          *fakeSCM
	broker, core string
	readyErr     error
}

func newWinMachine(t *testing.T) *winMachine {
	t.Helper()
	fastWaits(t)
	w := &winMachine{lay: WindowsLayout(t.TempDir()), scm: &fakeSCM{}}
	w.lay.SkipOwnerCheck = true
	src := t.TempDir()
	w.broker, w.core = filepath.Join(src, "noctis-broker.exe"), filepath.Join(src, "sing-box.exe")
	_ = os.WriteFile(w.broker, []byte("broker v1"), 0o755)
	_ = os.WriteFile(w.core, []byte("core v1"), 0o755)
	return w
}

func (w *winMachine) input(owner string) InstallInput {
	return InstallInput{
		Platform: winPlatform(w.scm),
		Version:  "1.7.0", BrokerSrc: w.broker, CoreSrc: w.core, CoreVersion: "1.13.13", Owner: owner,
		Render: func(a BrokerArgs) string {
			argv := []string{a.Program, "--endpoint", a.Endpoint, "--state", a.State}
			for _, o := range a.Owners {
				argv = append(argv, "--owner", o)
			}
			return WindowsCommandLine(append(argv, "--capture-core", a.Core, "--capture-digest", a.Digest))
		},
		Live: Live{
			Busy:      func() (string, error) { return "", nil },
			Unmanaged: func() (int, error) { return 0, nil },
			Ready:     func(string, time.Duration) error { return w.readyErr },
		},
	}
}

const sidA, sidB = "S-1-5-21-1-2-3-1001", "S-1-5-21-1-2-3-1002"

func TestInstallOnWindows(t *testing.T) {
	w := newWinMachine(t)
	res, err := Install(nil, w.lay, w.input(sidA))
	if err != nil {
		t.Fatal(err)
	}
	r := res.Receipt
	if res.Unchanged || r.GID != 0 || r.UID != 0 || r.GroupCreated || !reflect.DeepEqual([]string(r.Owners), []string{sidA}) {
		t.Fatalf("receipt = %+v", r)
	}
	if w.scm.created != 1 || w.scm.svc.state != stateRunning {
		t.Fatalf("service: created %d, state %d", w.scm.created, w.scm.svc.state)
	}
	args, err := winPlatform(w.scm).ReadArgs(nil, w.lay)
	if err != nil || args.Program != w.lay.BrokerIn(r.Dir) || args.Core != w.lay.CoreIn(r.Dir) || args.Digest != r.CoreSHA256 ||
		!reflect.DeepEqual(args.Owners, []string{sidA}) || args.State != w.lay.State || args.GID != 0 {
		t.Fatalf("the service runs %+v (%v)", args, err)
	}
	if read(t, w.lay.BrokerIn(r.Dir)) != "broker v1" || read(t, w.lay.CoreIn(r.Dir)) != "core v1" {
		t.Fatal("the version directory is not populated")
	}
	// The unblock copy sits at the stable path, beside the version directories.
	if read(t, filepath.Join(w.lay.Libexec, "noctis-broker.exe")) != "broker v1" || res.UnblockErr != nil {
		t.Fatalf("unblock copy: %v", res.UnblockErr)
	}
	// Again, as the same build and owner: nothing changes.
	again, err := Install(nil, w.lay, w.input(sidA))
	if err != nil || !again.Unchanged || w.scm.created != 1 || w.scm.updated != 0 {
		t.Fatalf("unchanged install: %+v %v (created %d updated %d)", again, err, w.scm.created, w.scm.updated)
	}
	// Another owner: the service is redefined with both.
	if res, err = Install(nil, w.lay, w.input(sidB)); err != nil || !reflect.DeepEqual([]string(res.Receipt.Owners), []string{sidA, sidB}) ||
		w.scm.updated != 1 || !strings.Contains(w.scm.svc.cfg.CommandLine, "--owner "+sidA+" --owner "+sidB) {
		t.Fatalf("second owner: %+v %v", res, err)
	}
	if res.Receipt.Dir != r.Dir || read(t, filepath.Join(w.lay.Libexec, "noctis-broker.exe")) != "broker v1" {
		t.Fatal("same build, new directory or new copy")
	}
}

func TestInstallOnWindowsRefusesABadOwner(t *testing.T) {
	w := newWinMachine(t)
	for _, owner := range []string{"", "BA", "S-1-", "me"} {
		if _, err := Install(nil, w.lay, w.input(owner)); err == nil {
			t.Errorf("owner %q accepted", owner)
		}
	}
	if w.scm.created != 0 {
		t.Fatal("a service was created for a bad owner")
	}
}

// A fresh install whose service never answers leaves no service behind.
func TestInstallOnWindowsRollsBackAFreshService(t *testing.T) {
	w := newWinMachine(t)
	w.readyErr = errors.New("no answer")
	_, err := Install(nil, w.lay, w.input(sidA))
	if err == nil || strings.Contains(err.Error(), "did not start again") {
		t.Fatalf("err = %v", err)
	}
	if w.scm.svc == nil || !w.scm.svc.deleted {
		t.Fatal("the new service stayed")
	}
}

// An upgrade whose service never answers puts the old command line back and
// starts the old service again.
func TestInstallOnWindowsRollsBackAnUpgrade(t *testing.T) {
	w := newWinMachine(t)
	first, err := Install(nil, w.lay, w.input(sidA))
	if err != nil {
		t.Fatal(err)
	}
	oldLine := w.scm.svc.cfg.CommandLine
	_ = os.WriteFile(w.broker, []byte("broker v2"), 0o755)
	w.readyErr = errors.New("no answer")
	if _, err := Install(nil, w.lay, w.input(sidA)); err == nil {
		t.Fatal("a failed upgrade succeeded")
	}
	if w.scm.svc.deleted || w.scm.svc.cfg.CommandLine != oldLine || w.scm.svc.state != stateRunning {
		t.Fatalf("after rollback: %+v", w.scm.svc)
	}
	if !exists(first.Receipt.Dir) || read(t, filepath.Join(w.lay.Libexec, "noctis-broker.exe")) != "broker v1" {
		t.Fatal("the old build or its unblock copy is gone")
	}
}

func TestUninstallOnWindows(t *testing.T) {
	w := newWinMachine(t)
	if _, err := Install(nil, w.lay, w.input(sidA)); err != nil {
		t.Fatal(err)
	}
	var recovered BrokerArgs
	res, err := Uninstall(nil, w.lay, UninstallInput{
		Live:     w.input(sidA).Live,
		Platform: winPlatform(w.scm),
		Recover:  func(a BrokerArgs) error { recovered = a; return nil },
		Verify:   func() error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !w.scm.svc.deleted || w.scm.svc.state != stateStopped || exists(w.lay.Libexec) || exists(w.lay.State) {
		t.Fatalf("left behind: service %+v", w.scm.svc)
	}
	if len(res.Removed) < 2 || res.Removed[0] != "service noctis-broker" || res.Removed[1] != w.lay.Libexec {
		t.Fatalf("removed %q", res.Removed)
	}
	if !reflect.DeepEqual(recovered.Owners, []string{sidA}) || !strings.HasSuffix(recovered.Core, "sing-box.exe") {
		t.Fatalf("recovered with %+v", recovered)
	}
}

// The CLI elevates the installed broker itself, and Windows deletes no file a
// running program was started from: the uninstaller moves its own image out
// of Libexec, beside it, and has it deleted at the next restart.
func TestUninstallOnWindowsRetiresItsOwnImage(t *testing.T) {
	var scheduled []string
	old := scheduleDelete
	t.Cleanup(func() { scheduleDelete = old })
	for _, tc := range []struct {
		name     string
		self     func(dir string, w *winMachine) string
		schedErr error
		retired  bool
	}{
		{"the version's broker", func(dir string, w *winMachine) string { return w.lay.BrokerIn(dir) }, nil, true},
		{"the unblock copy", func(_ string, w *winMachine) string { return w.lay.BrokerIn(w.lay.Libexec) }, nil, true},
		{"scheduling refused", func(dir string, w *winMachine) string { return w.lay.BrokerIn(dir) }, errors.New("access denied"), true},
		{"a broker elsewhere", func(_ string, w *winMachine) string { return w.broker }, nil, false},
		{"no image", func(string, *winMachine) string { return "" }, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheduled = nil
			scheduleDelete = func(p string) error { scheduled = append(scheduled, p); return tc.schedErr }
			w := newWinMachine(t)
			in, err := Install(nil, w.lay, w.input(sidA))
			if err != nil {
				t.Fatal(err)
			}
			self := tc.self(in.Receipt.Dir, w)
			res, err := Uninstall(nil, w.lay, UninstallInput{
				Live:     w.input(sidA).Live,
				Platform: winPlatform(w.scm),
				Recover:  func(BrokerArgs) error { return nil },
				Verify:   func() error { return nil },
				Self:     self,
			})
			if err != nil {
				t.Fatal(err)
			}
			if exists(w.lay.Libexec) {
				t.Fatal("Libexec stayed")
			}
			if !tc.retired {
				if res.PendingDelete != "" || len(scheduled) != 0 {
					t.Fatalf("retired %q, scheduled %q", res.PendingDelete, scheduled)
				}
				return
			}
			if filepath.Dir(res.PendingDelete) != filepath.Dir(w.lay.Libexec) ||
				!strings.HasPrefix(filepath.Base(res.PendingDelete), "noctis-broker.exe.") ||
				!strings.HasSuffix(res.PendingDelete, ".pending-delete") {
				t.Fatalf("pending %q", res.PendingDelete)
			}
			if read(t, res.PendingDelete) != "broker v1" || len(scheduled) != 1 || scheduled[0] != res.PendingDelete {
				t.Fatalf("scheduled %q", scheduled)
			}
			if !errors.Is(res.PendingErr, tc.schedErr) {
				t.Fatalf("pending error %v", res.PendingErr)
			}
		})
	}
}

// Unix deletes a running program's file: nothing is moved there.
func TestRetireSelfOnlyOnWindows(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "libexec", "noctis-broker")
	_ = os.MkdirAll(filepath.Dir(self), 0o755)
	_ = os.WriteFile(self, nil, 0o755)
	if to, err := retireSelf(Layout{Libexec: filepath.Dir(self)}, self, time.Now()); to != "" || err != nil || !exists(self) {
		t.Fatalf("unix layout: %q %v", to, err)
	}
	// Outside Libexec, even with a similar prefix.
	lay := Layout{Libexec: filepath.Join(dir, "Noctis"), Exe: ".exe"}
	other := filepath.Join(dir, "NoctisOther", "noctis-broker.exe")
	if to, err := retireSelf(lay, other, time.Now()); to != "" || err != nil {
		t.Fatalf("outside: %q %v", to, err)
	}
	// A rename that fails is the uninstall's failure: Libexec could not go.
	if _, err := retireSelf(lay, filepath.Join(lay.Libexec, "missing.exe"), time.Now()); err == nil {
		t.Fatal("a failed move was not reported")
	}
}

// Not back: the service is started again and the error names the unblock.
func TestUninstallOnWindowsGivesBack(t *testing.T) {
	w := newWinMachine(t)
	if _, err := Install(nil, w.lay, w.input(sidA)); err != nil {
		t.Fatal(err)
	}
	_, err := Uninstall(nil, w.lay, UninstallInput{
		Live:     w.input(sidA).Live,
		Platform: winPlatform(w.scm),
		Recover:  func(BrokerArgs) error { return nil },
		Verify:   func() error { return errors.New("filters remain") },
	})
	if !errors.Is(err, ErrNotRestored) || !strings.Contains(err.Error(), UnblockCommandFor(runtime.GOOS)) {
		t.Fatalf("err = %v", err)
	}
	if w.scm.svc.deleted || w.scm.svc.state != stateRunning || !exists(w.lay.Libexec) {
		t.Fatal("the service was not given back")
	}
}

// An untrusted directory in the installer's place is moved aside, never
// followed or emptied, and made afresh.
func TestPrepareDirsMovesAside(t *testing.T) {
	w := newWinMachine(t)
	_ = os.MkdirAll(w.lay.State, 0o755)
	_ = os.WriteFile(filepath.Join(w.lay.State, "tun.json"), []byte("planted"), 0o644)
	moved, err := prepareDirs(w.lay, []string{w.lay.State})
	if err != nil || len(moved) != 1 || moved[0].From != w.lay.State || !strings.HasPrefix(moved[0].To, w.lay.State+".untrusted-") {
		t.Fatalf("%+v %v", moved, err)
	}
	if read(t, filepath.Join(moved[0].To, "tun.json")) != "planted" || !emptyDir(w.lay.State) || !exists(w.lay.Libexec) {
		t.Fatal("not moved, or not made afresh")
	}
}

func TestMoveAsideName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Noctis")
	_ = os.Mkdir(dir, 0o755)
	to, err := moveAside(dir, time.Date(2026, 12, 6, 13, 4, 5, 0, time.FixedZone("x", 3600)))
	if err != nil || to != dir+".untrusted-20261206T120405Z" || !exists(to) || exists(dir) {
		t.Fatalf("%q %v", to, err)
	}
	if _, err := moveAside(dir, time.Now()); err == nil {
		t.Fatal("moved a directory that is not there")
	}
}

func TestKillCommand(t *testing.T) {
	if got := killCommand(WindowsLayout(""), 7); got != "taskkill /F /PID 7" {
		t.Errorf("%s", got)
	}
	if got := killCommand(DarwinLayout(""), 7); got != "sudo kill 7" {
		t.Errorf("%s", got)
	}
}

func TestPrepareManagedDirQuarantinesAPathThatAppearsAtCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Noctis")
	create := func(p string) error {
		if !exists(p) {
			if err := os.Mkdir(p, 0o755); err != nil {
				return err
			}
			if _, err := os.Stat(p + ".checked"); os.IsNotExist(err) {
				if err := os.WriteFile(p+".checked", nil, 0o600); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(p, "tun.json"), []byte("untrusted"), 0o600); err != nil {
					return err
				}
				return os.ErrExist
			}
			return nil
		}
		return os.ErrExist
	}
	untrusted := func(string) error { return errors.New("foreign owner") }
	moved, err := prepareManagedDir(path, create, untrusted, func(string) error {
		t.Fatal("the raced-in directory was secured in place")
		return nil
	})
	if err != nil || len(moved) != 1 || !emptyDir(path) {
		t.Fatalf("moved=%v, err=%v", moved, err)
	}
	if got := read(t, filepath.Join(moved[0].To, "tun.json")); got != "untrusted" {
		t.Fatalf("quarantined journal = %q", got)
	}
}

func TestPrepareManagedDirQuarantinesUntrustedChildren(t *testing.T) {
	path := t.TempDir()
	bad, good := filepath.Join(path, "tun.json"), filepath.Join(path, "good.json")
	// Set aside by an earlier install: left, not renamed again on every install.
	old := filepath.Join(path, "tun.json.untrusted-20261201T000000Z")
	for _, p := range []string{bad, good, old} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	secured := false
	moved, err := prepareManagedDir(path, func(string) error { return os.ErrExist }, func(p string) error {
		if p == old {
			t.Fatal("judged what is already set aside")
		}
		if p == bad {
			if !secured {
				t.Fatal("checked children before securing parent")
			}
			return errors.New("foreign write ACE")
		}
		return nil
	}, func(string) error { secured = true; return nil })
	if err != nil || len(moved) != 1 || moved[0].From != bad || !exists(good) || exists(bad) || !exists(old) {
		t.Fatalf("moved=%v, err=%v", moved, err)
	}
}

// An upgrade over a running service reserves it with Hold, not Busy (review
// H1): Busy is the plain status read and is not asked; a refused hold stops
// the upgrade before anything is staged or changed.
func TestUpgradeHoldsTheRunningService(t *testing.T) {
	w := newWinMachine(t)
	if _, err := Install(nil, w.lay, w.input(sidA)); err != nil {
		t.Fatal(err)
	}
	line, stops := w.scm.svc.cfg.CommandLine, w.scm.stops
	before, _ := os.ReadDir(w.lay.Libexec)
	_ = os.WriteFile(w.broker, []byte("broker v2"), 0o755)
	in := w.input(sidA)
	in.Live.Busy = func() (string, error) { t.Fatal("Busy asked instead of Hold"); return "", nil }
	held := 0
	in.Live.Hold = func() (string, error) { held++; return "a session holds system-proxy", nil }
	_, err := Install(nil, w.lay, in)
	if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "system-proxy") || held != 1 {
		t.Fatalf("err %v (held %d)", err, held)
	}
	// Inconclusive is busy too.
	in.Live.Hold = func() (string, error) { return "", errors.New("no answer") }
	if _, err := Install(nil, w.lay, in); !errors.Is(err, ErrBusy) {
		t.Fatalf("inconclusive: %v", err)
	}
	entries, _ := os.ReadDir(w.lay.Libexec)
	if w.scm.svc.cfg.CommandLine != line || w.scm.stops != stops || w.scm.updated != 0 || len(entries) != len(before) {
		t.Fatalf("a refused upgrade changed something: stops %d updated %d entries %d", w.scm.stops, w.scm.updated, len(entries))
	}
	// Held: the upgrade goes through, the recheck after the stop finds nothing.
	in.Live.Hold = func() (string, error) { return "", nil }
	rechecked := 0
	in.Live.Recheck = func() error {
		rechecked++
		if w.scm.svc.state != stateStopped {
			t.Error("rechecked before the old service stopped")
		}
		return nil
	}
	if res, err := Install(nil, w.lay, in); err != nil || rechecked != 1 || read(t, w.lay.BrokerIn(res.Receipt.Dir)) != "broker v2" {
		t.Fatalf("held upgrade: %v (rechecked %d)", err, rechecked)
	}
}

// An older broker cannot be held: a lease it granted between the status check
// and the stop shows after the stop, and the upgrade is undone, the old
// service started again on its old definition (review H1).
func TestUpgradeAbortsOnALeaseFoundAfterTheStop(t *testing.T) {
	w := newWinMachine(t)
	first, err := Install(nil, w.lay, w.input(sidA))
	if err != nil {
		t.Fatal(err)
	}
	line, starts := w.scm.svc.cfg.CommandLine, w.scm.starts
	_ = os.WriteFile(w.broker, []byte("broker v2"), 0o755)
	in := w.input(sidA)
	in.Live.Recheck = func() error { return errors.New("a capture journal appeared while the service stopped") }
	_, err = Install(nil, w.lay, in)
	if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "capture journal appeared") {
		t.Fatalf("err %v", err)
	}
	if w.scm.svc.cfg.CommandLine != line || w.scm.svc.state != stateRunning || w.scm.starts != starts+1 {
		t.Fatalf("not restarted on the old definition: %+v starts %d", w.scm.svc, w.scm.starts)
	}
	if r, _ := LoadReceipt(w.lay.Receipt); r == nil || r.Dir != first.Receipt.Dir {
		t.Fatalf("receipt %+v", r)
	}
}

// F4 concern 6: the capture journals unblock set aside (tun.json.corrupt-*)
// go with the state directory: after the uninstall nothing reads them. Any
// other name keeps the directory, as before.
func TestUninstallOnWindowsRemovesSetAsideJournals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		dirs  []string
		kept  bool
	}{
		{"set aside", []string{"tun.json.corrupt-1765000000000000000", "tun.json.corrupt-2"}, nil, false},
		{"set aside and a stranger", []string{"tun.json.corrupt-1", "notes.txt"}, nil, true},
		{"a look-alike name", []string{"tun.json.corrupt-1x"}, nil, true},
		{"a directory by the name", nil, []string{"tun.json.corrupt-3"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWinMachine(t)
			if _, err := Install(nil, w.lay, w.input(sidA)); err != nil {
				t.Fatal(err)
			}
			_ = os.MkdirAll(w.lay.State, 0o700)
			for _, f := range tc.files {
				_ = os.WriteFile(filepath.Join(w.lay.State, f), []byte("{"), 0o600)
			}
			for _, d := range tc.dirs {
				_ = os.Mkdir(filepath.Join(w.lay.State, d), 0o700)
			}
			res, err := Uninstall(nil, w.lay, UninstallInput{
				Live: w.input(sidA).Live, Platform: winPlatform(w.scm),
				Recover: func(BrokerArgs) error { return nil }, Verify: func() error { return nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			if res.KeptState != tc.kept || exists(w.lay.State) != tc.kept {
				t.Fatalf("kept %v, state there %v; removed %q", res.KeptState, exists(w.lay.State), res.Removed)
			}
			if !tc.kept && !slices.Contains(res.Removed, filepath.Join(w.lay.State, tc.files[0])) {
				t.Errorf("the set-aside journal is not named among the removed: %q", res.Removed)
			}
		})
	}
}
