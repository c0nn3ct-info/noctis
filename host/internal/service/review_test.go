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

// C1: a failed recovery hands the network back to the service it stopped, and
// the error carries the one command that unblocks the machine by hand.
func TestUninstallRestartsTheServiceWhenNotRestored(t *testing.T) {
	m, _ := installed(t, false)
	u := &unhooks{verifyErr: errors.New("the anchor still has rules")}
	_, err := Uninstall(m, m.lay, u.input(m))
	if !errors.Is(err, ErrNotRestored) || !strings.Contains(err.Error(), UnblockCommandFor(runtime.GOOS)) {
		t.Fatalf("err = %v", err)
	}
	if !m.loaded {
		t.Error("the service was left stopped with the network blocked")
	}
	in := u.input(m)
	in.Recover = func(BrokerArgs) error { return errors.New("pf: no access") }
	m.calls = nil
	if _, err := Uninstall(m, m.lay, in); err == nil || !strings.Contains(err.Error(), UnblockCommandFor(runtime.GOOS)) || !m.loaded {
		t.Fatalf("recover failure: %v, loaded %v", err, m.loaded)
	}
}

// I1: another core with the same broker is another version directory; the
// live one is never rewritten in place, so a failed update leaves it whole.
func TestInstallAnotherCoreIsAnotherDir(t *testing.T) {
	m := newMachine(t)
	first, err := Install(m, m.lay, m.input(501))
	if err != nil {
		t.Fatal(err)
	}
	m.writeSources("broker v1", "core v2")
	m.failBootstrap = true
	if _, err := Install(m, m.lay, m.input(501)); err == nil {
		t.Fatal("expected the start to fail")
	}
	if read(t, filepath.Join(first.Receipt.Dir, "sing-box")) != "core v1" {
		t.Fatal("the live version dir was rewritten")
	}
	m.failBootstrap = false
	res, err := Install(m, m.lay, m.input(501))
	if err != nil || res.Receipt.Dir == first.Receipt.Dir {
		t.Fatalf("a new core reused the dir: %+v (%v)", res.Receipt.Dir, err)
	}
}

// I2: a service launchd has loaded but that does not answer is restarted by an
// install that otherwise has nothing to do.
func TestInstallUnchangedKicksADeadService(t *testing.T) {
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	in := m.input(501)
	answered := false
	in.Live.Ready = func(string, time.Duration) error {
		if answered {
			return nil
		}
		return errors.New("no answer")
	}
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if len(argv) > 1 && argv[1] == "kickstart" {
			answered = true
			return "", nil, true
		}
		return h(argv)
	}
	res, err := Install(m, m.lay, in)
	if err != nil || !res.Unchanged || !m.ran("launchctl", "kickstart", "-k", "system/"+Label) {
		t.Fatalf("res %+v (%v), calls %q", res, err, m.calls)
	}
}

// I3: nothing is created or changed under a directory root does not own.
func TestInstallChecksOwnershipBeforeTouching(t *testing.T) {
	m := newMachine(t)
	m.lay.SkipOwnerCheck = false
	if _, err := Install(m, m.lay, m.input(501)); err == nil {
		t.Fatal("installed under a user's directory")
	}
	if exists(m.lay.Libexec) || exists(m.lay.State) || m.ranPrefix("dscl", ".", "-create") {
		t.Error("touched the machine before checking who owns it")
	}
}

// I4: a failure before the old service was stopped leaves it running, untouched.
func TestInstallEarlyFailureLeavesTheOldServiceRunning(t *testing.T) {
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	m.writeSources("broker v2", "core v1")
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if argv[0] == "plutil" {
			return "", errors.New("Encountered unexpected element"), true
		}
		return h(argv)
	}
	m.calls = nil
	if _, err := Install(m, m.lay, m.input(501)); err == nil {
		t.Fatal("a bad plist installed")
	}
	if m.ranPrefix("launchctl", "bootout") || !m.loaded {
		t.Errorf("the old service was restarted: %q", m.calls)
	}
}

// I4: a rollback that cannot start the old service says so.
func TestInstallRollbackFailureIsReported(t *testing.T) {
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	m.writeSources("broker v2", "core v1")
	m.failBootstrap = true
	_, err := Install(m, m.lay, m.input(501))
	if err == nil || strings.Count(err.Error(), "Bootstrap failed") < 2 {
		t.Fatalf("the rollback's own failure was hidden: %v", err)
	}
}

// I5: the label is enabled before it is bootstrapped; a disabled label would
// refuse the bootstrap.
func TestInstallEnablesBeforeBootstrap(t *testing.T) {
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	en, boot := -1, -1
	for i, c := range m.calls {
		if len(c) > 1 && c[1] == "enable" && en < 0 {
			en = i
		}
		if len(c) > 1 && c[1] == "bootstrap" && boot < 0 {
			boot = i
		}
	}
	if en < 0 || boot < 0 || en > boot {
		t.Fatalf("enable %d, bootstrap %d", en, boot)
	}
}

// I6: an empty proxy journal directory is nothing unfinished.
func TestStateIdleWithAnEmptyJournalDir(t *testing.T) {
	dir := t.TempDir()
	_ = os.Mkdir(filepath.Join(dir, "journal"), 0o700)
	if !stateIdle(dir, false) {
		t.Error("an empty journal dir kept the state")
	}
	_ = os.WriteFile(filepath.Join(dir, "journal", "s1.json"), []byte("{"), 0o600)
	if stateIdle(dir, false) {
		t.Error("a journal file read as idle")
	}
}

// I7: a group made by an install that then failed goes with the rollback.
func TestInstallRollbackRemovesTheGroupItMade(t *testing.T) {
	m := newMachine(t)
	m.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "", errNotFound)
	m.on("dscl . -list /Groups PrimaryGroupID", "", nil)
	m.on("dscl . -list /Users UniqueID", "", nil)
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if argv[0] == "dscl" && len(argv) > 2 && (argv[2] == "-create" || argv[2] == "-delete") {
			return "", nil, true
		}
		return h(argv)
	}
	m.failBootstrap = true
	if _, err := Install(m, m.lay, m.input(501)); err == nil {
		t.Fatal("expected failure")
	}
	if !m.ran("dscl", ".", "-delete", "/Groups/noctis-gw") {
		t.Errorf("the group made by a failed install stayed: %q", m.calls)
	}
}

func TestReviveLeavesABusyServiceAndReportsAFailedKick(t *testing.T) {
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	in := m.input(501)
	in.Live.Ready = func(string, time.Duration) error { return errors.New("no answer") }
	m.busy = "a session holds machine/tun"
	if _, err := Install(m, m.lay, in); err != nil || m.ranPrefix("launchctl", "kickstart") {
		t.Fatalf("a busy service was kicked: %v %q", err, m.calls)
	}
	m.busy = ""
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if len(argv) > 1 && argv[1] == "kickstart" {
			return "", errors.New("kickstart failed"), true
		}
		return h(argv)
	}
	if _, err := Install(m, m.lay, in); err == nil || !strings.Contains(err.Error(), "kickstart failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckOwnershipOfTheReceipt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows: \"/\" is C:\\, which is no installer's leaf there; acl_test.go and winsvc_test.go cover Windows' ownership rules")
	}
	lay := DarwinLayout("")
	lay.Libexec, lay.State = "/", "/"
	lay.Plist, lay.Newsyslog = "/x", "/x"
	lay.Receipt = filepath.Join(t.TempDir(), "install.json")
	if _, err := checkOwnership(lay); err != nil {
		t.Fatalf("no receipt: %v", err)
	}
	_ = os.WriteFile(lay.Receipt, []byte("{}"), 0o644)
	if _, err := checkOwnership(lay); err == nil {
		t.Fatal("a user's receipt passed")
	}
}

func TestTrustedDir(t *testing.T) {
	if trustedDir(Layout{}, t.TempDir()) {
		t.Error("a user's dir is trusted")
	}
}

func TestUninstallGiveBackStartFails(t *testing.T) {
	m, _ := installed(t, false)
	m.failBootstrap = true
	u := &unhooks{verifyErr: errors.New("anchor")}
	_, err := Uninstall(m, m.lay, u.input(m))
	if err == nil || !strings.Contains(err.Error(), "did not start again") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallPlaceFailureRemovesTheGroupItMade(t *testing.T) {
	m := newMachine(t)
	m.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "", errNotFound)
	m.on("dscl . -list /Groups PrimaryGroupID", "", nil)
	m.on("dscl . -list /Users UniqueID", "", nil)
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if argv[0] == "dscl" && len(argv) > 2 && (argv[2] == "-create" || argv[2] == "-delete") {
			return "", nil, true
		}
		return h(argv)
	}
	// A libexec nobody can write into: staging the version fails.
	_ = os.MkdirAll(m.lay.Libexec, 0o755)
	_ = os.Chmod(m.lay.Libexec, 0o555)
	t.Cleanup(func() { _ = os.Chmod(m.lay.Libexec, 0o755) })
	if _, err := Install(m, m.lay, m.input(501)); err == nil {
		t.Skip("running as root: the read-only directory was written")
	}
	if !m.ran("dscl", ".", "-delete", "/Groups/noctis-gw") {
		t.Errorf("the group made before the failure stayed: %q", m.calls)
	}
}

func TestUnblockCommandFor(t *testing.T) {
	if UnblockCommandFor("darwin") != UnblockCommand || UnblockCommandFor("linux") != UnblockCommandLinux || UnblockCommandFor("freebsd") != "" {
		t.Error("UnblockCommandFor picks the wrong command")
	}
	// The filter goes last: while it stands nothing leaks, and the rest still points into a dead tunnel.
	if !strings.HasSuffix(UnblockCommandLinux, "nft delete table inet noctis") {
		t.Errorf("the linux command does not end with the filter: %s", UnblockCommandLinux)
	}
}
