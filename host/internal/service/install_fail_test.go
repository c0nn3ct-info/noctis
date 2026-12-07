package service

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Every way an install can fail ends in an error and with no new service.
func TestInstallFailures(t *testing.T) {
	waitExit, pollEvery = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() { waitExit, pollEvery = 10*time.Second, 200*time.Millisecond })
	boom := errors.New("boom")
	for name, tc := range map[string]struct {
		prep func(m *machine, in *InstallInput)
		want string
	}{
		// The OS's own words: "no such file or directory", or Windows' "cannot
		// find the file"; "not a directory", or Windows' "cannot find the path".
		"no broker": {func(m *machine, in *InstallInput) { in.BrokerSrc += ".none" }, syscall.ENOENT.Error()},
		"no core":   {func(m *machine, in *InstallInput) { in.CoreSrc += ".none" }, syscall.ENOENT.Error()},
		"bad receipt": {func(m *machine, in *InstallInput) {
			_ = os.MkdirAll(m.lay.Libexec, 0o755)
			_ = os.WriteFile(m.lay.Receipt, []byte("{"), 0o644)
		}, "receipt"},
		"unmanaged fails": {func(m *machine, in *InstallInput) { in.Live.Unmanaged = func() (int, error) { return 0, boom } }, "boom"},
		"no group": {func(m *machine, in *InstallInput) {
			m.on("dscl . -read /Groups/noctis-gw PrimaryGroupID", "", errNotFound)
		}, "unexpected command"},
		"lint fails": {func(m *machine, in *InstallInput) {
			h := m.handle
			m.handle = func(argv []string) (string, error, bool) {
				if argv[0] == "plutil" {
					return "", errors.New("Encountered unexpected element"), true
				}
				return h(argv)
			}
		}, "unexpected element"},
		"enable fails": {func(m *machine, in *InstallInput) {
			h := m.handle
			m.handle = func(argv []string) (string, error, bool) {
				if len(argv) > 1 && argv[1] == "enable" {
					return "", boom, true
				}
				return h(argv)
			}
		}, "boom"},
		"state is a file": {func(m *machine, in *InstallInput) {
			_ = os.MkdirAll(filepath.Dir(m.lay.State), 0o755)
			_ = os.WriteFile(m.lay.State, nil, 0o600)
		}, syscall.ENOTDIR.Error()},
		"newsyslog dir is a file": {func(m *machine, in *InstallInput) {
			_ = os.MkdirAll(filepath.Dir(filepath.Dir(m.lay.Newsyslog)), 0o755)
			_ = os.WriteFile(filepath.Dir(m.lay.Newsyslog), nil, 0o600)
		}, syscall.ENOTDIR.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			in := m.input(501)
			tc.prep(m, &in)
			_, err := Install(m, m.lay, in)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if m.loaded {
				t.Error("a failed install left a service loaded")
			}
		})
	}
}

func TestInstallOldServiceWillNotStop(t *testing.T) {
	waitExit, pollEvery = 20*time.Millisecond, time.Millisecond
	t.Cleanup(func() { waitExit, pollEvery = 10*time.Second, 200*time.Millisecond })
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	m.writeSources("broker v2", "core v1")
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if len(argv) > 1 && argv[1] == "bootout" {
			return "", nil, true // launchd accepts it, the process lingers
		}
		return h(argv)
	}
	if _, err := Install(m, m.lay, m.input(501)); err == nil || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallBootoutFails(t *testing.T) {
	waitExit, pollEvery = 20*time.Millisecond, time.Millisecond
	t.Cleanup(func() { waitExit, pollEvery = 10*time.Second, 200*time.Millisecond })
	m := newMachine(t)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	m.writeSources("broker v2", "core v1")
	h := m.handle
	m.handle = func(argv []string) (string, error, bool) {
		if len(argv) > 1 && argv[1] == "bootout" {
			return "", errors.New("Boot-out failed: 5"), true
		}
		return h(argv)
	}
	if _, err := Install(m, m.lay, m.input(501)); err == nil || !strings.Contains(err.Error(), "Boot-out") {
		t.Fatalf("err = %v", err)
	}
}

// A version directory that holds other files than these is rebuilt; one that
// holds exactly these is reused and survives a rollback.
func TestInstallVersionDirReuseAndRebuild(t *testing.T) {
	m := newMachine(t)
	first, err := Install(m, m.lay, m.input(501))
	if err != nil {
		t.Fatal(err)
	}
	// Same files, a new owner: the dir is reused, so a failed start keeps it.
	m.failBootstrap = true
	if _, err := Install(m, m.lay, m.input(502)); err == nil {
		t.Fatal("expected the start to fail")
	}
	if _, err := os.Stat(first.Receipt.Dir); err != nil {
		t.Fatal("a reused dir was removed by a rollback")
	}
	m.failBootstrap = false
	// Tampered contents are replaced.
	_ = os.WriteFile(filepath.Join(first.Receipt.Dir, "sing-box"), []byte("tampered"), 0o755)
	if _, err := Install(m, m.lay, m.input(502)); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(first.Receipt.Dir, "sing-box")) != "core v1" {
		t.Error("a tampered core was kept")
	}
}

func TestInstallChecksOwnershipOnARealRoot(t *testing.T) {
	m := newMachine(t)
	m.lay.SkipOwnerCheck = false
	if _, err := Install(m, m.lay, m.input(501)); err == nil {
		t.Fatal("installed under a directory root does not own")
	}
}

func TestRootOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows: rootOnly is judgeLeaf there, which C:\\ fails by design (Authenticated Users' inheritable entries); acl_test.go covers the leaf and ancestor rules")
	}
	if err := rootOnly(t.TempDir()); err == nil || !strings.Contains(err.Error(), "not root's alone") {
		t.Errorf("a user's dir passed: %v", err)
	}
	if err := rootOnly("/"); err != nil {
		t.Errorf("/ failed: %v", err)
	}
	if err := rootOnly(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a missing path passed")
	}
}

// The real macOS layout sits under /etc, which is a root-owned symlink into
// /private. A check that refuses every symlink on the way up refuses the
// machine itself.
func TestCheckOwnershipFollowsRootSymlinks(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the /etc symlink is macOS's")
	}
	if _, err := checkOwnership(DarwinLayout("")); err != nil {
		t.Fatalf("the real layout was refused: %v", err)
	}
}

// A symlink someone else owns can be pointed anywhere, so it is refused even
// when it points somewhere root's.
func TestCheckOwnershipRefusesAUsersSymlink(t *testing.T) {
	link := filepath.Join(t.TempDir(), "etc")
	if err := os.Symlink("/", link); err != nil {
		t.Fatal(err)
	}
	if err := rootChain(filepath.Join(link, "newsyslog.d")); err == nil {
		t.Fatal("a user's symlink was trusted")
	}
}
