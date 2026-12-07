package service

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// networkdLayout is a scratch layout whose drop-in sits inside the temp dir.
func networkdLayout(t *testing.T) Layout {
	t.Helper()
	return Layout{SkipOwnerCheck: true, NetworkdDropIn: filepath.Join(t.TempDir(), "networkd.conf.d", "noctis.conf")}
}

func networkdFake(active bool) *fakeSystem {
	f := newFake()
	if active {
		f.on("systemctl is-active systemd-networkd", "active\n", nil)
	} else {
		f.on("systemctl is-active systemd-networkd", "inactive\n", errors.New("exit status 3"))
	}
	f.on("systemctl restart systemd-networkd", "", nil)
	return f
}

func TestEnsureNetworkdSkipsWhenNetworkdIsNotRunning(t *testing.T) {
	lay, f := networkdLayout(t), networkdFake(false)
	got := EnsureNetworkd(f, lay, true)
	if got != (Networkd{}) {
		t.Errorf("result = %+v", got)
	}
	if exists(lay.NetworkdDropIn) || f.ranPrefix("systemctl", "restart") {
		t.Errorf("did work with networkd stopped: %q", f.calls)
	}
}

func TestEnsureNetworkdWritesAndRestarts(t *testing.T) {
	lay, f := networkdLayout(t), networkdFake(true)
	got := EnsureNetworkd(f, lay, true)
	if got.State != "restarted" || got.Err != nil || got.Path != lay.NetworkdDropIn {
		t.Fatalf("result = %+v", got)
	}
	if read(t, lay.NetworkdDropIn) != networkdDropInText {
		t.Errorf("drop-in = %q", read(t, lay.NetworkdDropIn))
	}
	if fi, _ := os.Stat(lay.NetworkdDropIn); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644 { // networkd is linux's
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if !f.ran("systemctl", "restart", "systemd-networkd") {
		t.Errorf("calls = %q", f.calls)
	}
}

func TestEnsureNetworkdKeepsAnIdenticalDropIn(t *testing.T) {
	lay, f := networkdLayout(t), networkdFake(true)
	_ = os.MkdirAll(filepath.Dir(lay.NetworkdDropIn), 0o755)
	_ = os.WriteFile(lay.NetworkdDropIn, []byte(networkdDropInText), 0o644)
	got := EnsureNetworkd(f, lay, true)
	if got.State != "kept" || got.Err != nil || f.ranPrefix("systemctl", "restart") {
		t.Errorf("result = %+v, calls %q", got, f.calls)
	}
}

func TestEnsureNetworkdWithoutRestart(t *testing.T) {
	lay, f := networkdLayout(t), networkdFake(true)
	got := EnsureNetworkd(f, lay, false)
	if got.State != "written" || got.Err != nil || f.ranPrefix("systemctl", "restart") || !exists(lay.NetworkdDropIn) {
		t.Errorf("result = %+v, calls %q", got, f.calls)
	}
}

func TestEnsureNetworkdReportsAFailedRestart(t *testing.T) {
	lay, f := networkdLayout(t), networkdFake(true)
	f.on("systemctl restart systemd-networkd", "", errors.New("boom"))
	got := EnsureNetworkd(f, lay, true)
	if got.State != "written" || got.Err == nil || !strings.Contains(got.Err.Error(), "systemctl restart systemd-networkd") {
		t.Errorf("result = %+v", got)
	}
}

func TestInstallUnchangedDoesNotRestartNetworkdUnderASession(t *testing.T) {
	m := newMachine(t)
	m.lay.NetworkdDropIn = filepath.Join(t.TempDir(), "networkd.conf.d", "noctis.conf")
	m.on("systemctl is-active systemd-networkd", "active\n", nil)
	m.on("systemctl restart systemd-networkd", "", nil)
	if _, err := Install(m, m.lay, m.input(501)); err != nil {
		t.Fatal(err)
	}
	// The first install restarted networkd and wrote the file; start from a state without it.
	if err := os.Remove(m.lay.NetworkdDropIn); err != nil {
		t.Fatal(err)
	}
	m.calls, m.busy = nil, "session 4db4bc2d"
	res, err := Install(m, m.lay, m.input(501))
	if err != nil || !res.Unchanged {
		t.Fatalf("second install = %+v (%v)", res, err)
	}
	if res.Networkd.State != "written" || m.ranPrefix("systemctl", "restart") {
		t.Errorf("networkd = %+v, calls %q", res.Networkd, m.calls)
	}
	// With the session gone the same reinstall restarts it.
	_ = os.Remove(m.lay.NetworkdDropIn)
	m.calls, m.busy = nil, ""
	res, err = Install(m, m.lay, m.input(501))
	if err != nil || res.Networkd.State != "restarted" || !m.ran("systemctl", "restart", "systemd-networkd") {
		t.Errorf("idle reinstall: %+v (%v), calls %q", res.Networkd, err, m.calls)
	}
}

func TestUninstallRemovesTheNetworkdDropIn(t *testing.T) {
	m, _ := installed(t, false)
	m.lay.NetworkdDropIn = filepath.Join(t.TempDir(), "networkd.conf.d", "noctis.conf")
	_ = os.MkdirAll(filepath.Dir(m.lay.NetworkdDropIn), 0o755)
	_ = os.WriteFile(m.lay.NetworkdDropIn, []byte(networkdDropInText), 0o644)
	u := &unhooks{}
	res, err := Uninstall(m, m.lay, u.input(m))
	if err != nil {
		t.Fatal(err)
	}
	if exists(m.lay.NetworkdDropIn) || !contains(res.Removed, m.lay.NetworkdDropIn) || m.ranPrefix("systemctl") {
		t.Errorf("removed %q, calls %q", res.Removed, m.calls)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
