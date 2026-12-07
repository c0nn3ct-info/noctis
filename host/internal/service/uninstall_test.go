package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type unhooks struct {
	recovered []BrokerArgs
	verifyErr error
}

func (u *unhooks) input(m *machine) UninstallInput {
	return UninstallInput{
		Platform: DarwinPlatform{},
		Live:     Live{Busy: func() (string, error) { return m.busy, nil }},
		Recover:  func(a BrokerArgs) error { u.recovered = append(u.recovered, a); return nil },
		Verify:   func() error { return u.verifyErr },
	}
}

func installed(t *testing.T, created bool) (*machine, Receipt) {
	t.Helper()
	m := newMachine(t)
	if created {
		m.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "", errNotFound)
		m.on("dscl . -list /Groups PrimaryGroupID", "", nil)
		m.on("dscl . -list /Users UniqueID", "", nil)
		h := m.handle
		m.handle = func(argv []string) (string, error, bool) {
			if len(argv) > 2 && argv[0] == "dscl" && (argv[2] == "-create" || argv[2] == "-delete") {
				return "", nil, true
			}
			return h(argv)
		}
	}
	res, err := Install(m, m.lay, m.input(501))
	if err != nil {
		t.Fatal(err)
	}
	// What launchd reads back is what the plist names.
	argv, _ := json.Marshal([]string{filepath.Join(res.Receipt.Dir, "noctis-broker"), "--endpoint", m.lay.Endpoint,
		"--state", m.lay.State, "--owner", "501", "--gateway-gid", "380",
		"--capture-core", filepath.Join(res.Receipt.Dir, "sing-box"), "--capture-digest", res.Receipt.CoreSHA256})
	m.on("plutil -extract ProgramArguments json -o - "+m.lay.Plist, string(argv), nil)
	m.calls = nil
	return m, res.Receipt
}

func TestUninstallRemovesEverything(t *testing.T) {
	m, r := installed(t, true)
	// dscl prints "No such key" on stderr and exits 0 for a group with no members.
	m.on("dscl . -read /Groups/noctis-gw GroupMembership", "", nil)
	_ = os.MkdirAll(filepath.Join(m.lay.State, "capture"), 0o700)
	u := &unhooks{}
	res, err := Uninstall(m, m.lay, u.input(m))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{m.lay.Plist, m.lay.Newsyslog, m.lay.Libexec, m.lay.State} {
		if exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
	if m.loaded || !m.ran("dscl", ".", "-delete", "/Groups/noctis-gw") || res.KeptState || res.GroupKept {
		t.Errorf("result %+v, calls %q", res, m.calls)
	}
	if len(u.recovered) != 1 || u.recovered[0].GID != 380 || u.recovered[0].Core != filepath.Join(r.Dir, "sing-box") || u.recovered[0].State != m.lay.State {
		t.Errorf("recovered with %+v", u.recovered)
	}
	if len(res.Removed) == 0 {
		t.Error("removed nothing it says")
	}
}

func TestUninstallRefusesWhenBusy(t *testing.T) {
	m, _ := installed(t, false)
	m.busy = "session 4db4bc2d"
	if _, err := Uninstall(m, m.lay, (&unhooks{}).input(m)); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	if !exists(m.lay.Plist) || !m.loaded {
		t.Error("a busy service was touched")
	}
	in := (&unhooks{}).input(m)
	in.Live.Busy = func() (string, error) { return "", errors.New("unreadable") }
	if _, err := Uninstall(m, m.lay, in); !errors.Is(err, ErrBusy) {
		t.Fatalf("unknown liveness: %v", err)
	}
}

func TestUninstallKeepsAllWhenNotRestored(t *testing.T) {
	m, _ := installed(t, true)
	u := &unhooks{verifyErr: errors.New("anchor com.apple/noctis still has rules")}
	_, err := Uninstall(m, m.lay, u.input(m))
	if !errors.Is(err, ErrNotRestored) || !strings.Contains(err.Error(), "still has rules") {
		t.Fatalf("err = %v", err)
	}
	for _, p := range []string{m.lay.Plist, m.lay.Libexec, m.lay.Receipt} {
		if !exists(p) {
			t.Errorf("%s was removed while the network was not back", p)
		}
	}
	if m.ranPrefix("dscl", ".", "-delete") {
		t.Error("the group went")
	}
}

func TestUninstallRecoverFails(t *testing.T) {
	m, _ := installed(t, false)
	in := (&unhooks{}).input(m)
	in.Recover = func(BrokerArgs) error { return errors.New("pf: no access") }
	if _, err := Uninstall(m, m.lay, in); err == nil || !strings.Contains(err.Error(), "pf: no access") || !exists(m.lay.Plist) {
		t.Fatalf("err = %v", err)
	}
}

func TestUninstallKeepsForeignGroup(t *testing.T) {
	m, _ := installed(t, false)
	res, err := Uninstall(m, m.lay, (&unhooks{}).input(m))
	if err != nil || !res.GroupKept || m.ranPrefix("dscl", ".", "-delete") {
		t.Fatalf("res %+v (%v) calls %q", res, err, m.calls)
	}
}

func TestUninstallKeepsGroupWithMembers(t *testing.T) {
	m, _ := installed(t, true)
	m.on("dscl . -read /Groups/noctis-gw GroupMembership", "GroupMembership: someone\n", nil)
	res, err := Uninstall(m, m.lay, (&unhooks{}).input(m))
	if err != nil || !res.GroupKept || m.ranPrefix("dscl", ".", "-delete") {
		t.Fatalf("res %+v (%v)", res, err)
	}
}

func TestUninstallWithoutReceiptUsesPlist(t *testing.T) {
	m, r := installed(t, false)
	_ = os.Remove(m.lay.Receipt)
	u := &unhooks{}
	if _, err := Uninstall(m, m.lay, u.input(m)); err != nil {
		t.Fatal(err)
	}
	if len(u.recovered) != 1 || u.recovered[0].Digest != r.CoreSHA256 || exists(m.lay.Libexec) {
		t.Errorf("recovered with %+v", u.recovered)
	}
}

func TestUninstallWithoutPlistUsesReceipt(t *testing.T) {
	m, r := installed(t, false)
	_ = os.Remove(m.lay.Plist)
	m.loaded = false
	u := &unhooks{}
	if _, err := Uninstall(m, m.lay, u.input(m)); err != nil {
		t.Fatal(err)
	}
	if len(u.recovered) != 1 || u.recovered[0].Core != filepath.Join(r.Dir, "sing-box") || u.recovered[0].GID != 380 || u.recovered[0].Digest != r.CoreSHA256 {
		t.Errorf("recovered with %+v", u.recovered)
	}
}

func TestUninstallWithNothingButDir(t *testing.T) {
	m := newMachine(t)
	_ = os.MkdirAll(filepath.Join(m.lay.Libexec, "1.7.0-aaaaaaaaaaaa"), 0o755)
	u := &unhooks{}
	if _, err := Uninstall(m, m.lay, u.input(m)); err != nil {
		t.Fatal(err)
	}
	if exists(m.lay.Libexec) || len(u.recovered) != 1 || u.recovered[0].State != m.lay.State || u.recovered[0].GID != 0 {
		t.Errorf("recovered with %+v", u.recovered)
	}
}

func TestUninstallKeepsStateWithLiveJournal(t *testing.T) {
	m, _ := installed(t, false)
	_ = os.WriteFile(filepath.Join(m.lay.State, "tun.json.stale-20261117"), []byte("{}"), 0o600)
	res, err := Uninstall(m, m.lay, (&unhooks{}).input(m))
	if err != nil || !res.KeptState || !exists(m.lay.State) {
		t.Fatalf("res %+v (%v)", res, err)
	}
}

func TestStateIdle(t *testing.T) {
	dir, write := journalState(t)
	if !stateIdle(dir, false) || !stateIdle(filepath.Join(dir, "none"), false) {
		t.Error("an empty state is not idle")
	}
	write(`{"phase":"done"}`)
	if !stateIdle(dir, false) {
		t.Error("a done journal is not idle")
	}
	write(`{"phase":"active"}`)
	if stateIdle(dir, false) {
		t.Error("an active journal is idle")
	}
	write(`{`)
	if stateIdle(dir, false) {
		t.Error("a broken journal is idle")
	}
}

func TestUninstallServiceWillNotStop(t *testing.T) {
	waitExit = 1
	t.Cleanup(func() { waitExit = 10e9 })
	m, _ := installed(t, false)
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if len(argv) > 1 && argv[1] == "bootout" {
			return "", nil, true
		}
		return h(argv)
	}
	if _, err := Uninstall(m, m.lay, (&unhooks{}).input(m)); err == nil || !exists(m.lay.Plist) {
		t.Fatalf("err = %v", err)
	}
}

func TestGroupEmpty(t *testing.T) {
	f := newFake()
	f.on("dscl . -read /Groups/noctis-gw GroupMembership", "", errors.New("No such key: GroupMembership"))
	if !groupEmpty(f) {
		t.Error("no key read as members")
	}
	f.on("dscl . -read /Groups/noctis-gw GroupMembership", "", errNotFound)
	if groupEmpty(f) {
		t.Error("an unreadable group read as empty")
	}
}

// On macOS and linux a set-aside capture journal still keeps the state
// directory, as it always has.
func TestUninstallKeepsSetAsideJournalOffWindows(t *testing.T) {
	m, _ := installed(t, false)
	_ = os.WriteFile(filepath.Join(m.lay.State, "tun.json.corrupt-1"), []byte("{"), 0o600)
	res, err := Uninstall(m, m.lay, (&unhooks{}).input(m))
	if err != nil || !res.KeptState || !exists(m.lay.State) {
		t.Fatalf("res %+v (%v)", res, err)
	}
}

// The recovery the uninstall runs is the broker once more, after the service
// manager removed the runtime directory: on linux it makes the directory and the
// capture directory in it again. Nothing of the service may stay behind.
func TestUninstallRemovesTheRuntimeDirTheRecoveryMade(t *testing.T) {
	m, _ := installed(t, false)
	m.lay.RunDir = filepath.Join(t.TempDir(), "run", "noctis")
	u := &unhooks{}
	in := u.input(m)
	in.Recover = func(a BrokerArgs) error {
		u.recovered = append(u.recovered, a)
		return os.MkdirAll(filepath.Join(m.lay.RunDir, "capture"), 0o700)
	}
	res, err := Uninstall(m, m.lay, in)
	if err != nil {
		t.Fatal(err)
	}
	if exists(m.lay.RunDir) || !contains(res.Removed, m.lay.RunDir) {
		t.Errorf("runtime dir left behind; removed %q", res.Removed)
	}
	if !exists(filepath.Dir(m.lay.RunDir)) {
		t.Error("the runtime directory's parent went too")
	}
}
