package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// readOnlyDir makes dir refuse new and removed entries for the rest of the
// test, and skips where a mode does not bind (Windows, or root).
func readOnlyDir(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a directory mode does not stop this user")
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

// withNewGroup scripts dscl so the install makes the gateway group; deleteErr
// is what removing it answers.
func withNewGroup(m *machine, deleteErr error) {
	m.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "", errNotFound)
	m.on("dscl . -list /Groups PrimaryGroupID", "", nil)
	m.on("dscl . -list /Users UniqueID", "", nil)
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if argv[0] == "dscl" && len(argv) > 2 {
			switch argv[2] {
			case "-create":
				return "", nil, true
			case "-delete":
				return "", deleteErr, true
			}
		}
		return h(argv)
	}
}

// A rotation rule that cannot be written fails the install after the
// definition went in: the definition goes again and nothing is left loaded.
func TestInstallNewsyslogWriteFailureIsUndone(t *testing.T) {
	m := newMachine(t)
	// A rule path that is a directory with something in it: the rename over it fails.
	if err := os.MkdirAll(filepath.Join(m.lay.Newsyslog, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Install(m, m.lay, m.input(501))
	if err == nil {
		t.Fatal("an unwritable log rotation rule installed")
	}
	if exists(m.lay.Plist) || m.loaded || exists(m.lay.Receipt) {
		t.Errorf("left behind: plist %v loaded %v receipt %v", exists(m.lay.Plist), m.loaded, exists(m.lay.Receipt))
	}
	entries, _ := os.ReadDir(m.lay.Libexec)
	for _, e := range entries {
		if e.IsDir() {
			t.Errorf("the version directory %s was kept", e.Name())
		}
	}
}

// The rollback of a failed install reports a group it could not remove next
// to the failure that started it, so neither hides the other.
func TestInstallRollbackReportsAGroupItCouldNotDelete(t *testing.T) {
	m := newMachine(t)
	withNewGroup(m, errors.New("dscl: delete refused"))
	m.failBootstrap = true
	_, err := Install(m, m.lay, m.input(501))
	if err == nil || !strings.Contains(err.Error(), "Bootstrap failed") || !strings.Contains(err.Error(), "delete refused") {
		t.Fatalf("err = %v", err)
	}
}

// A receipt that cannot be written is an install that failed, not a silent
// success the next status would contradict, and it is undone like any other: a
// service nothing records is one no update and no uninstall would know about.
func TestInstallReceiptWriteFailureIsUndone(t *testing.T) {
	m := newMachine(t)
	in := m.input(501)
	// Once the service answers, something takes the receipt's name.
	in.Live.Ready = func(string, time.Duration) error {
		return os.MkdirAll(filepath.Join(m.lay.Receipt, "keep"), 0o755)
	}
	if _, err := Install(m, m.lay, in); err == nil {
		t.Fatal("an install that could not record itself reported success")
	}
	if m.loaded || exists(m.lay.Plist) {
		t.Errorf("left behind: loaded %v, plist %v", m.loaded, exists(m.lay.Plist))
	}
	entries, _ := os.ReadDir(m.lay.Libexec)
	for _, e := range entries {
		if e.Name() != filepath.Base(m.lay.Receipt) {
			t.Errorf("%s was kept", e.Name())
		}
	}
}

// The same failure in an update puts the previous version back: its definition,
// its directory and its receipt, and the service is running again.
func TestUpdateReceiptWriteFailureRestoresThePrevious(t *testing.T) {
	m := newMachine(t)
	first, err := Install(m, m.lay, m.input(501))
	if err != nil {
		t.Fatal(err)
	}
	plist, receipt := read(t, m.lay.Plist), read(t, m.lay.Receipt)
	m.writeSources("broker v2", "core v1")
	in := m.input(501)
	in.Live.Ready = func(string, time.Duration) error {
		return os.MkdirAll(filepath.Join(m.lay.Receipt+".new", "keep"), 0o755)
	}
	if _, err := Install(m, m.lay, in); err == nil {
		t.Fatal("an update that could not record itself reported success")
	}
	if read(t, m.lay.Plist) != plist || read(t, m.lay.Receipt) != receipt {
		t.Error("the previous definition or receipt was not kept")
	}
	if !m.loaded || !exists(first.Receipt.Dir) {
		t.Errorf("the previous service: loaded %v, directory %v", m.loaded, exists(first.Receipt.Dir))
	}
}

// Whatever the copy step cannot do, no half-made version directory is kept
// and the staging directory is gone.
func TestPlaceVersionFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		prep func(m *machine, lay *Layout, broker, core *string, coreSum *string)
		want string
	}{
		"broker source unreadable": {func(m *machine, _ *Layout, broker, _, _ *string) { *broker += ".none" }, ""},
		"core changed under the copy": {func(_ *machine, _ *Layout, _, _, coreSum *string) {
			*coreSum = strings.Repeat("0", 64)
		}, "changed while it was copied"},
		"libexec missing": {func(_ *machine, lay *Layout, _, _, _ *string) { lay.Libexec += ".none" }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			_ = os.MkdirAll(m.lay.Libexec, 0o755)
			broker, core := m.broker, m.core
			coreSum, err := fileSHA(core)
			if err != nil {
				t.Fatal(err)
			}
			brokerSum, _ := fileSHA(broker)
			lay := m.lay
			tc.prep(m, &lay, &broker, &core, &coreSum)
			dir := lay.VersionDir("1.7.0", "b-c")
			made, err := placeVersion(lay, dir, broker, core, brokerSum, coreSum)
			if err == nil || made || (tc.want == "" && !errors.Is(err, fs.ErrNotExist)) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("made %v, err = %v; want %q", made, err, tc.want)
			}
			if exists(dir) {
				t.Error("a version directory was published")
			}
			entries, _ := os.ReadDir(m.lay.Libexec)
			if len(entries) != 0 {
				t.Errorf("left in libexec: %v", entries)
			}
		})
	}
}

// The version directory is renamed into place last; a name that cannot take
// it fails the placement and removes the staging copy.
func TestPlaceVersionRenameFails(t *testing.T) {
	m := newMachine(t)
	_ = os.MkdirAll(m.lay.Libexec, 0o755)
	coreSum, _ := fileSHA(m.core)
	brokerSum, _ := fileSHA(m.broker)
	dir := filepath.Join(m.lay.Libexec, "missing-parent", "1.7.0-x")
	if made, err := placeVersion(m.lay, dir, m.broker, m.core, brokerSum, coreSum); err == nil || made {
		t.Fatalf("made %v, err = %v", made, err)
	}
	if entries, _ := os.ReadDir(m.lay.Libexec); len(entries) != 0 {
		t.Errorf("staging left in libexec: %v", entries)
	}
}

func TestCopyFileFailures(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	_ = os.WriteFile(src, []byte("payload"), 0o644)
	if err := copyFile(filepath.Join(dir, "none"), filepath.Join(dir, "a"), true); err == nil {
		t.Error("a missing source was copied")
	}
	taken := filepath.Join(dir, "taken")
	_ = os.WriteFile(taken, []byte("old"), 0o644)
	if err := copyFile(src, taken, true); err == nil || read(t, taken) != "old" {
		t.Errorf("a file that was already there was overwritten (%v)", err)
	}
	// A directory opens but does not read: the copy ends in an error, not an empty file.
	if err := copyFile(dir, filepath.Join(dir, "b"), true); err == nil {
		t.Error("a directory was copied as a file")
	}
	if _, err := fileSHA(dir); err == nil {
		t.Error("a directory had a digest")
	}
}

// The emergency unblock's copy of the broker: placed once, left alone while it
// matches, and a failed refresh leaves no half-copy.
func TestPlaceUnblock(t *testing.T) {
	m := newMachine(t)
	lay := m.lay
	lay.Exe = ".exe"
	if err := placeUnblock(Layout{}, "x"); err != nil {
		t.Fatalf("a layout without executables placed something: %v", err)
	}
	dir := filepath.Join(lay.Libexec, "1.7.0-x")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(lay.BrokerIn(dir), []byte("broker v1"), 0o755)
	if err := placeUnblock(lay, dir); err != nil {
		t.Fatal(err)
	}
	dst := unblockPath(lay)
	if read(t, dst) != "broker v1" || exists(dst+".new") {
		t.Fatalf("copy = %q", read(t, dst))
	}
	// An older build's copy is replaced by the build that stands.
	_ = os.WriteFile(lay.BrokerIn(dir), []byte("broker v2"), 0o755)
	if err := placeUnblock(lay, dir); err != nil || read(t, dst) != "broker v2" {
		t.Fatalf("copy = %q (%v)", read(t, dst), err)
	}
	// The build that stands is not there to copy.
	if err := placeUnblock(lay, filepath.Join(lay.Libexec, "gone")); err == nil || exists(dst+".new") {
		t.Errorf("err = %v, half-copy kept: %v", err, exists(dst+".new"))
	}
	// A copy that cannot be replaced (a directory holds its name) is reported.
	_ = os.Remove(dst)
	_ = os.MkdirAll(filepath.Join(dst, "keep"), 0o755)
	if err := placeUnblock(lay, dir); err == nil || exists(dst+".new") {
		t.Errorf("err = %v, half-copy kept: %v", err, exists(dst+".new"))
	}
}

// A directory that cannot be set aside stops the install before it made
// anything, and says which one.
func TestPrepareDirsAsideFailure(t *testing.T) {
	m := newMachine(t)
	gone := filepath.Join(t.TempDir(), "never-made")
	moved, err := prepareDirs(m.lay, []string{gone})
	if err == nil || len(moved) != 0 || !strings.Contains(err.Error(), gone) {
		t.Fatalf("moved %v, err = %v", moved, err)
	}
	if exists(m.lay.Libexec) {
		t.Error("directories were made after the failure")
	}
}

// prepareManagedDir fails closed at every step it takes.
func TestPrepareManagedDirFailures(t *testing.T) {
	boom := errors.New("boom")
	trusting := func(string) error { return nil }
	distrusting := func(string) error { return errors.New("foreign owner") }
	noSecure := func(string) error { t.Error("secured"); return nil }
	t.Run("the untrusted directory cannot be set aside", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "Noctis")
		// Reported as there, but gone by the time it is moved.
		create := func(string) error { return os.ErrExist }
		moved, err := prepareManagedDir(path, create, distrusting, noSecure)
		if err == nil || len(moved) != 0 || !strings.Contains(err.Error(), "moving the untrusted") {
			t.Fatalf("moved %v, err = %v", moved, err)
		}
	})
	t.Run("a trusted directory that cannot be secured", func(t *testing.T) {
		create := func(string) error { return os.ErrExist }
		_, err := prepareManagedDir(t.TempDir(), create, trusting, func(string) error { return boom })
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("the directory cannot be read once made", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "never-made")
		_, err := prepareManagedDir(path, func(string) error { return nil }, trusting, noSecure)
		if err == nil || errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a child that cannot be set aside", func(t *testing.T) {
		path := t.TempDir()
		_ = os.WriteFile(filepath.Join(path, "tun.json"), []byte("x"), 0o600)
		// The child is judged untrusted and vanishes before it is moved.
		trust := func(p string) error {
			_ = os.Remove(p)
			return errors.New("foreign owner")
		}
		moved, err := prepareManagedDir(path, func(string) error { return nil }, trust, noSecure)
		if err == nil || len(moved) != 0 || !strings.Contains(err.Error(), "moving the untrusted") {
			t.Fatalf("moved %v, err = %v", moved, err)
		}
	})
	t.Run("what was set aside before is left where it is", func(t *testing.T) {
		path := t.TempDir()
		old := filepath.Join(path, "tun.json.untrusted-20261206T120405Z")
		_ = os.WriteFile(old, []byte("x"), 0o600)
		moved, err := prepareManagedDir(path, func(string) error { return nil }, distrusting, noSecure)
		if err != nil || len(moved) != 0 || !exists(old) {
			t.Fatalf("moved %v, err = %v", moved, err)
		}
	})
}

// A missing directory under a root's own tree needs no moving aside.
func TestCheckOwnershipOfMissingDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows: \"/\" is no installer's directory there")
	}
	lay := Layout{MoveAside: true, Libexec: "/noctis-test-absent/libexec", State: "/noctis-test-absent/state"}
	aside, err := checkOwnership(lay)
	if err != nil || len(aside) != 0 {
		t.Fatalf("aside %v, err = %v", aside, err)
	}
}

// An uninstall cannot finish what it cannot remove: the error is returned with
// what already went, and the group is not touched past the failure.
func TestUninstallRemovalFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		parent func(m *machine) string
		// removed is what must be in Result.Removed when the uninstall stops.
		removed func(m *machine) string
	}{
		"the definition": {func(m *machine) string { return filepath.Dir(m.lay.Plist) }, nil},
		"the rotation rule": {func(m *machine) string { return filepath.Dir(m.lay.Newsyslog) },
			func(m *machine) string { return m.lay.Plist }},
		"the state": {func(m *machine) string { return filepath.Dir(m.lay.State) },
			func(m *machine) string { return m.lay.Libexec }},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := installed(t, true)
			readOnlyDir(t, tc.parent(m))
			res, err := Uninstall(m, m.lay, (&unhooks{}).input(m))
			if err == nil {
				t.Fatal("an uninstall that could not remove its files succeeded")
			}
			if tc.removed != nil && !contains(res.Removed, tc.removed(m)) {
				t.Errorf("removed = %q, want %s in it", res.Removed, tc.removed(m))
			}
			if m.ranPrefix("dscl", ".", "-delete") && name != "the state" {
				t.Errorf("the group went before the files: %q", m.calls)
			}
		})
	}
}

// A group that cannot be deleted ends the uninstall with an error and the
// group reported as kept.
func TestUninstallGroupDeleteFails(t *testing.T) {
	m, _ := installed(t, true)
	m.on("dscl . -read /Groups/noctis-gw GroupMembership", "", nil)
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if argv[0] == "dscl" && len(argv) > 2 && argv[2] == "-delete" {
			return "", errors.New("dscl: delete refused"), true
		}
		return h(argv)
	}
	res, err := Uninstall(m, m.lay, (&unhooks{}).input(m))
	if err == nil || !strings.Contains(err.Error(), "delete refused") || !res.GroupKept {
		t.Fatalf("res %+v, err = %v", res, err)
	}
}

// A platform that cannot tell whether the service runs stops the uninstall
// before anything is stopped or recovered.
type unknownRunning struct{ DarwinPlatform }

func (unknownRunning) Running(System) (bool, error) {
	return false, errors.New("the service manager does not answer")
}

func TestUninstallRunningUnknown(t *testing.T) {
	m, _ := installed(t, false)
	u := &unhooks{}
	in := u.input(m)
	in.Platform = unknownRunning{}
	if _, err := Uninstall(m, m.lay, in); err == nil || !strings.Contains(err.Error(), "does not answer") {
		t.Fatalf("err = %v", err)
	}
	if len(u.recovered) != 0 || !exists(m.lay.Plist) || !m.loaded {
		t.Error("the service was touched although its state was unknown")
	}
}

// The uninstaller's own image sits in the directory about to go; one that
// cannot be moved out stops the uninstall with the definition already gone.
func TestUninstallRetireSelfFails(t *testing.T) {
	m, _ := installed(t, false)
	m.lay.Exe = ".exe"
	in := (&unhooks{}).input(m)
	in.Self = filepath.Join(m.lay.Libexec, "noctis-broker.exe")
	res, err := Uninstall(m, m.lay, in)
	if err == nil || !strings.Contains(err.Error(), "moving the running") {
		t.Fatalf("err = %v", err)
	}
	if !contains(res.Removed, m.lay.Plist) || !exists(m.lay.Libexec) {
		t.Errorf("removed %q, libexec kept: %v", res.Removed, exists(m.lay.Libexec))
	}
}

func TestStateMark(t *testing.T) {
	dir := t.TempDir()
	if StateMark(dir) != "" {
		t.Errorf("an empty state has a mark: %q", StateMark(dir))
	}
	_ = os.WriteFile(filepath.Join(dir, "tun.json"), []byte("{}"), 0o600)
	_ = os.MkdirAll(filepath.Join(dir, "journal"), 0o700)
	_ = os.WriteFile(filepath.Join(dir, "journal", "a.json"), []byte("{}"), 0o600)
	empty := StateMark(dir)
	if !strings.Contains(empty, "tun.json 2 ") || !strings.Contains(empty, filepath.Join("journal", "a.json")+" 2 ") {
		t.Fatalf("mark = %q", empty)
	}
	// A proxy journal written between two marks makes them differ.
	_ = os.WriteFile(filepath.Join(dir, "journal", "b.json"), []byte("{}"), 0o600)
	if StateMark(dir) == empty {
		t.Error("a new journal left the mark unchanged")
	}
}

func TestSetScheduleDeleteForTests(t *testing.T) {
	var got string
	restore := SetScheduleDeleteForTests(func(p string) error { got = p; return errors.New("scheduled") })
	if err := scheduleDelete("x.pending-delete"); err == nil || err.Error() != "scheduled" || got != "x.pending-delete" {
		t.Errorf("replacement not in use: %q %v", got, err)
	}
	restore()
	got = ""
	_ = scheduleDelete("y")
	if got != "" {
		t.Error("the replacement outlived restore")
	}
}

// A definition that cannot be removed is an error, not a name in Removed.
func TestRemoveDefinitionFailure(t *testing.T) {
	m := newMachine(t)
	_ = os.MkdirAll(filepath.Dir(m.lay.Plist), 0o755)
	_ = os.WriteFile(m.lay.Plist, []byte("x"), 0o644)
	readOnlyDir(t, filepath.Dir(m.lay.Plist))
	what, err := removeDefinition(m, m.lay, DarwinPlatform{})
	if err == nil || what != "" || !exists(m.lay.Plist) {
		t.Fatalf("what %q, err = %v", what, err)
	}
}

// The plist is written beside its place first; where that fails nothing is
// linted or moved.
func TestDarwinPlaceDefinitionWriteFails(t *testing.T) {
	m := newMachine(t)
	if err := (DarwinPlatform{}).PlaceDefinition(m, m.lay, "plist"); err == nil {
		t.Fatal("a definition went into a directory that is not there")
	}
	if len(m.calls) != 0 {
		t.Errorf("ran %q", m.calls)
	}
}

// A unit placed for the first time is "loaded" for systemd before it was ever
// started. Undoing that install has no previous service to bring back, and the
// failure it reports is the one that happened, not a second one about it.
func TestFirstInstallOnLinuxUndoneNamesNoPreviousService(t *testing.T) {
	lay := LinuxLayout(t.TempDir())
	lay.SkipOwnerCheck = true
	src := t.TempDir()
	broker, core := filepath.Join(src, "noctis-broker"), filepath.Join(src, "sing-box")
	_ = os.WriteFile(broker, []byte("b"), 0o755)
	_ = os.WriteFile(core, []byte("c"), 0o755)
	f, unit := newFake(), Label+".service"
	enabled := 0
	f.handle = func(argv []string) (string, error, bool) {
		switch strings.Join(argv, " ") {
		case "getent passwd noctis-gw":
			return gwEntry, nil, true
		case "systemctl show --property=LoadState --value " + unit:
			if exists(lay.Plist) {
				return "loaded\n", nil, true
			}
			return "not-found\n", nil, true
		case "systemctl daemon-reload", "systemctl disable --now " + unit:
			return "", nil, true
		case "systemctl is-active " + unit:
			return "inactive\n", errors.New("exit status 3"), true
		case "systemctl enable --now " + unit:
			if !exists(lay.Plist) {
				return "", errors.New("Unit " + unit + " does not exist"), true
			}
			enabled++
			return "", nil, true
		}
		return "", nil, false
	}
	_, err := Install(f, lay, InstallInput{
		Platform: LinuxPlatform{}, Version: "1.7.0", BrokerSrc: broker, CoreSrc: core, CoreVersion: "1.13.13", Owner: "1000",
		Render: func(BrokerArgs) string { return "[Service]\nExecStart=x\n" },
		Live: Live{
			Busy:      func() (string, error) { return "", nil },
			Unmanaged: func() (int, error) { return 0, nil },
			Ready:     func(string, time.Duration) error { return errors.New("no answer") },
		},
	})
	if err == nil || err.Error() != "no answer" {
		t.Fatalf("err = %v", err)
	}
	if enabled != 1 || exists(lay.Plist) {
		t.Errorf("started %d times, unit left %v", enabled, exists(lay.Plist))
	}
}
