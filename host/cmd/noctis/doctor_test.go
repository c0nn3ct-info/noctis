package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/service"
	"noctis/internal/testcore"
)

// fakeCores puts fake core binaries on PATH that print a version banner.
func fakeCores(t *testing.T, versions map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for name, banner := range versions {
		versionCore(t, filepath.Join(dir, name), banner)
	}
	t.Setenv("PATH", dir)
	t.Setenv("SINGBOX_BIN", "")
	t.Setenv("XRAY_BIN", "")
	t.Setenv("MIHOMO_BIN", "")
}

// versionCore makes a core at path that prints banner: a shell script, or on
// Windows this test binary as testcore.Script links it. testcore.Exe(path) is
// its file.
func versionCore(t *testing.T, path, banner string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if err := testcore.Script(path, banner, exe); err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho '"+banner+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorCommand(t *testing.T) {
	sandbox(t)
	fakeCores(t, map[string]string{"sing-box": "sing-box version 1.13.21", "mihomo": "Mihomo Meta v1.19.27"})
	out, errw, code := exec(t, "doctor")
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errw)
	}
	for _, want := range []string{"Cores:", "sing-box 1.13.21", "mihomo 1.19.27", "xray not found", "preferred core: auto", "Directories:", "data"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	out, _, code = exec(t, "doctor", "--json")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	var got struct {
		Cores []struct {
			ID, Version string
			Available   bool
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Cores) != 3 || !got.Cores[0].Available || got.Cores[0].Version != "1.13.21" || got.Cores[1].Available {
		t.Errorf("json: %+v (%v)", got, err)
	}
	// A core whose banner carries no version is found, with the reason.
	fakeCores(t, map[string]string{"xray": "no numbers"})
	out, _, _ = exec(t, "doctor")
	if !strings.Contains(out, "xray (version unknown") {
		t.Errorf("unknown version:\n%s", out)
	}
}

func TestDoctorFailures(t *testing.T) {
	sandbox(t)
	fakeCores(t, map[string]string{})
	if _, _, code := exec(t, "doctor", "extra"); code != exitUsage {
		t.Errorf("extra arg: exit %d", code)
	}
	var errw strings.Builder
	if code := run([]string{"doctor", "--json"}, failWriter{}, &errw); code != exitError {
		t.Errorf("json write failure: exit %d", code)
	}
	if code := run([]string{"doctor"}, failWriter{}, &errw); code != exitError {
		t.Errorf("text write failure: exit %d", code)
	}
	corruptStore(t)
	if _, e, code := exec(t, "doctor"); code != exitError || !strings.Contains(e, "corrupt") {
		t.Errorf("corrupt: exit %d, stderr %q", code, e)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", "")
	if _, _, code := exec(t, "doctor"); code != exitError {
		t.Errorf("no home: exit %d", code)
	}
}

// The component's three states as the diagnostic words them. An installed
// component cannot be produced on a machine that has none, so the line is
// proved here rather than through a command run.
func TestPrivilegedLine(t *testing.T) {
	cat := i18n.Default
	got := privilegedLine(cat, "darwin", app.PrivilegedStatus{Installed: true, Endpoint: "/var/run/noctis/broker.sock"})
	if !strings.Contains(got, "installed") || !strings.Contains(got, "broker.sock") {
		t.Errorf("installed line = %q", got)
	}
	if got := privilegedLine(cat, "darwin", app.PrivilegedStatus{}); !strings.Contains(got, "defined for this platform") {
		t.Errorf("no-endpoint line = %q", got)
	}
	got = privilegedLine(cat, "darwin", app.PrivilegedStatus{Endpoint: "/x", Reason: "nothing at /x"})
	if !strings.Contains(got, "not available") || !strings.Contains(got, "nothing at /x") {
		t.Errorf("absent line = %q", got)
	}
}

// The stranded-capture hint is the design's own way out (§5), in the catalogue,
// as one command that is safe to paste: the broker's DNS entry is removed first
// and the anchor flushed only if reading the key back says it is gone (scutil
// exits 0 whether or not a removal took, so its exit status gates nothing). The other order, or the flush alone,
// would lift the filter with the system's DNS still pointed at an address that
// routes out en0 in clear text.
func TestDoctorStrandedHintCarriesTheManualWayOut(t *testing.T) {
	const cmd = `printf 'remove State:/Network/Service/NoctisTun/DNS\n' | sudo scutil; printf 'show State:/Network/Service/NoctisTun/DNS\n' | sudo scutil | grep -q 'No such key' && sudo pfctl -a com.apple/noctis -F all`
	hint := i18n.Default.T("doctor.privileged.stranded")
	i := strings.Index(hint, cmd)
	if i < 0 {
		t.Fatalf("the hint does not carry the command:\n%s", hint)
	}
	if strings.Contains(hint[:i]+hint[i+len(cmd):], "pfctl") {
		t.Fatalf("the hint names a flush apart from the one command:\n%s", hint)
	}
}

// Each state of the installed service says what to do about it.
func TestPrivilegedLineNamesWhatToDo(t *testing.T) {
	cat := i18n.Default
	ep := "/var/run/noctis/broker.sock"
	for state, want := range map[app.ServiceState][]string{
		app.ServiceRunning:  {"installed at " + ep, "1.7.0", "ba7816bf8f01"},
		app.ServiceAbsent:   {"not installed", `noctis service install`},
		app.ServiceStopped:  {"not answering", "EOF", `noctis service install`},
		app.ServiceDisabled: {"Login Items"},
		app.ServiceOutdated: {"1.7.0", `noctis service install`},
		app.ServiceNotOwner: {"uid 502", "as this user"},
	} {
		reason := map[app.ServiceState]string{app.ServiceStopped: "EOF", app.ServiceNotOwner: "uid 502 is not an owner"}[state]
		got := privilegedLine(cat, "darwin", app.PrivilegedStatus{Endpoint: ep, Installed: state == app.ServiceRunning,
			Service: app.ServiceStatus{State: state, Version: "1.7.0", Build: "ba7816bf8f01", Reason: reason}})
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", state, got, w)
			}
		}
	}
}

func TestPrivilegedLineDisabledByOS(t *testing.T) {
	st := app.PrivilegedStatus{Endpoint: "/run/noctis/broker.sock", Service: app.ServiceStatus{State: app.ServiceDisabled}}
	got := privilegedLine(i18n.Default, "linux", st)
	if !strings.Contains(got, "systemctl enable --now") || !strings.Contains(got, "systemctl unmask") || strings.Contains(got, "Login Items") {
		t.Errorf("linux disabled line = %q", got)
	}
	if got := privilegedLine(i18n.Default, "darwin", st); !strings.Contains(got, "Login Items") || strings.Contains(got, "systemctl") {
		t.Errorf("darwin disabled line = %q", got)
	}
}

func TestPrivilegedLineUnsupported(t *testing.T) {
	got := privilegedLine(i18n.Default, "linux", app.PrivilegedStatus{UnsupportedOS: "linux", Endpoint: "/run/noctis/broker.sock"})
	if !strings.Contains(got, "not supported on linux yet") {
		t.Errorf("unsupported line = %q", got)
	}
}

func TestDoctorPrintsLinuxFacts(t *testing.T) {
	cat := i18n.Default
	join := func(f app.LinuxFacts) string { return strings.Join(linuxBlock(cat, &f), "\n") }
	got := join(app.LinuxFacts{})
	for _, want := range []string{"Mode 3 on linux:", "nft", "missing", "install nftables", "systemd", "mode 3 needs systemd", "none from other programs"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "containers") {
		t.Errorf("docker line without Docker:\n%s", got)
	}
	got = join(app.LinuxFacts{NFT: "/usr/bin/nft", Systemd: true, ForeignRules: []string{"3543352056", "77"}, Docker: true})
	for _, want := range []string{"/usr/bin/nft", "yes", "3543352056, 77", "containers go through the tunnel; this machine reaches them directly"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "install nftables") || strings.Contains(got, "none from other programs") {
		t.Errorf("stale lines in:\n%s", got)
	}
}

func TestDoctorPrintsNetworkd(t *testing.T) {
	cat := i18n.Default
	join := func(f app.LinuxFacts) string { return strings.Join(linuxBlock(cat, &f), "\n") }
	got := join(app.LinuxFacts{Networkd: "kept"})
	if !strings.Contains(got, "keeps mode 3's routing rules (/etc/systemd/networkd.conf.d/noctis.conf)") {
		t.Errorf("kept line missing:\n%s", got)
	}
	got = join(app.LinuxFacts{Networkd: "missing"})
	if !strings.Contains(got, "removes other programs' routing rules when it restarts; noctis service install makes it keep mode 3's") {
		t.Errorf("missing line missing:\n%s", got)
	}
	if got = join(app.LinuxFacts{}); strings.Contains(got, "networkd") {
		t.Errorf("networkd line without networkd:\n%s", got)
	}
}

func TestStrandedHintPerOS(t *testing.T) {
	cat := i18n.Default
	if h := strandedHint(cat, "linux-amd64"); !strings.Contains(h, "nft delete table inet noctis") || strings.Contains(h, "pfctl") {
		t.Errorf("linux hint:\n%s", h)
	}
	if h := strandedHint(cat, "darwin-arm64"); !strings.Contains(h, "pfctl") {
		t.Errorf("darwin hint:\n%s", h)
	}
}

func TestWindowsTexts(t *testing.T) {
	cat := i18n.Default
	st := app.PrivilegedStatus{Endpoint: `\\.\pipe\noctis-broker`, Service: app.ServiceStatus{State: app.ServiceDisabled}}
	got := privilegedLine(cat, "windows", st)
	if !strings.Contains(got, "services.msc") || !strings.Contains(got, "sc.exe config noctis-broker start= auto") ||
		strings.Contains(got, "Login Items") || strings.Contains(got, "systemctl") {
		t.Errorf("windows disabled line = %q", got)
	}
	h := strandedHint(cat, "windows-arm64")
	if !strings.Contains(h, service.UnblockCommandFor("windows")) || !strings.Contains(h, "administrator") ||
		strings.Contains(h, "pfctl") || strings.Contains(h, "sudo") || strings.Contains(h, "socket") {
		t.Errorf("windows hint:\n%s", h)
	}
	r := restoreFailedLine(cat, "windows", "i/o timeout")
	if !strings.Contains(r, service.UnblockCommandFor("windows")) || !strings.Contains(r, "administrator") {
		t.Errorf("windows restore line = %q", r)
	}
	if r := restoreFailedLine(cat, "linux", "i/o timeout"); !strings.Contains(r, service.UnblockCommandFor("linux")) || strings.Contains(r, "administrator") {
		t.Errorf("linux restore line = %q", r)
	}
	for _, k := range []string{"service.installingWindows", "service.uninstallingWindows"} {
		if m := cat.T(k, "dir", `C:\Program Files\Noctis`); strings.Contains(m, "sudo") || !strings.Contains(m, "administrator approval") {
			t.Errorf("%s = %q", k, m)
		}
	}
}

func TestDoctorPrintsWindowsFacts(t *testing.T) {
	cat := i18n.Default
	join := func(f app.WindowsFacts) string { return strings.Join(windowsBlock(cat, &f), "\n") }
	n := 14
	got := join(app.WindowsFacts{BFE: "running", Service: "running", Filters: &n, Adapter: true})
	for _, want := range []string{"Mode 3 on Windows:", "filter engine", "running", "noctis-broker running", "14 from Noctis", "noctis0"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	got = join(app.WindowsFacts{BFE: "stopped", Service: "absent", FiltersDenied: true})
	for _, want := range []string{"stopped — mode 3 needs", "noctis-broker absent", "unknown (needs an administrator)", "no noctis0"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	zero := 0
	if got = join(app.WindowsFacts{BFE: "running", Service: "stopped", Filters: &zero}); !strings.Contains(got, "none from Noctis") {
		t.Errorf("no filters:\n%s", got)
	}
	if got = join(app.WindowsFacts{BFE: "running", FiltersError: "engine gone"}); !strings.Contains(got, "unknown: engine gone") {
		t.Errorf("filters error:\n%s", got)
	}
	if got = join(app.WindowsFacts{BFE: "running", IPv6Off: true}); !strings.Contains(got, "mode 3 blocks IPv6 instead of proxying it") {
		t.Errorf("ipv6 off:\n%s", got)
	}
	if got = join(app.WindowsFacts{BFE: "running"}); strings.Contains(got, "ipv6") {
		t.Errorf("ipv6 line without ipv6 off:\n%s", got)
	}
}

func TestDoctorSaysTheBootNotice(t *testing.T) {
	cat := i18n.Default
	if got := bootNoticeLine(cat, app.PrivilegedStatus{}); got != "" {
		t.Errorf("no notice: %q", got)
	}
	p := app.PrivilegedStatus{Service: app.ServiceStatus{BootNotice: "the network was already up (eth0 had a default route)\x1b[2J"}}
	got := bootNoticeLine(cat, p)
	if !strings.HasPrefix(got, "at the last boot: the network was already up") || strings.Contains(got, "\x1b") {
		t.Errorf("notice line = %q", got)
	}
}
