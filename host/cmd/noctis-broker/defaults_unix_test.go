//go:build !windows

package main

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"noctis/internal/service"
)

// fakeBin puts an executable shell script named name first on PATH, so a
// command the broker runs by name runs this instead of the machine's own.
func fakeBin(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The service seams, as they are before a test replaces them, do what a
// broker with nothing to talk to would: ask, and report what came back.
func TestDefaultSeamsWithNothingToReach(t *testing.T) {
	dead := filepath.Join(t.TempDir(), "none.sock")
	if _, err := brokerStatus(dead); err == nil {
		t.Error("status from an endpoint nobody listens on")
	}
	if c, err := brokerDrain(dead); err == nil {
		c()
		t.Error("a drain on an endpoint nobody listens on")
	}
	if _, err := verifyRoutesOn(1); err == nil {
		t.Error("a route table was read off Windows")
	}
	if pids, err := brokerPIDs(); pids != nil || err != nil {
		t.Errorf("broker processes off Windows: %v %v", pids, err)
	}
	if windowsElevated() {
		t.Error("an elevated administrator off Windows")
	}
	if _, err := serviceRecord(); err == nil {
		t.Error("an SCM record off Windows")
	}
	if _, err := openProcess(1); err == nil {
		t.Error("an SCM process off Windows")
	}
	if _, err := holdRestarts(); err == nil {
		t.Error("an SCM restart policy off Windows")
	}
	lay, err := serviceLayout()
	want, werr := service.LayoutFor(serviceGOOS, "")
	if err != nil != (werr != nil) || lay.Endpoint != want.Endpoint {
		t.Errorf("layout %+v (%v), want %+v (%v)", lay, err, want, werr)
	}
}

// Windows' cache flush goes through the system runner, with its arguments.
func TestFlushDNSCacheRunsIpconfig(t *testing.T) {
	sys, _ := serviceSeams(t)
	if err := flushDNSCache(); err != nil {
		t.Fatal(err)
	}
	if len(sys.calls) != 1 || sys.calls[0] != "ipconfig /flushdns" {
		t.Errorf("calls = %q", sys.calls)
	}
}

// The policy rules are read from `ip -j <family> rule show`; a failure carries
// what ip said on stderr, so the log names the reason.
func TestVerifyIPRulesReadsIP(t *testing.T) {
	fakeBin(t, "ip", `echo "$@"`)
	out, err := verifyIPRules("-6")
	if err != nil || strings.TrimSpace(string(out)) != "-j -6 rule show" {
		t.Fatalf("out %q err %v", out, err)
	}
	fakeBin(t, "ip", `echo "RTNETLINK answers: Address family not supported by protocol" >&2; exit 2`)
	_, err = verifyIPRules("-6")
	if err == nil || !strings.Contains(err.Error(), "exit status 2: RTNETLINK answers: Address family not supported") {
		t.Fatalf("err = %v", err)
	}
	// On linux the answer is asked for in English, which verifyRestoredLinux matches.
	if runtime.GOOS == "linux" {
		fakeBin(t, "ip", `echo "$LC_ALL" >&2; exit 1`)
		if _, err := verifyIPRules("-4"); err == nil || !strings.Contains(err.Error(), ": C") {
			t.Errorf("locale: %v", err)
		}
	}
	// A failure with nothing on stderr is the bare exit status.
	fakeBin(t, "ip", `exit 3`)
	if _, err := verifyIPRules("-4"); err == nil || err.Error() != "exit status 3" {
		t.Errorf("silent failure: %v", err)
	}
}

// systemd's answers are bounded and trimmed, whatever systemctl prints.
func TestSystemctlAnswers(t *testing.T) {
	fakeBin(t, "systemctl", `case "$1" in is-system-running) echo "  starting  ";; is-active) echo active;; esac`)
	if got := systemState(); got != "starting" {
		t.Errorf("system state %q", got)
	}
	if !unitActive("network-pre.target") {
		t.Error("an active unit read as inactive")
	}
	fakeBin(t, "systemctl", `echo inactive; exit 3`)
	if unitActive("network-pre.target") {
		t.Error("an inactive unit read as active")
	}
	// No systemctl at all (macOS, a container): nothing is claimed.
	t.Setenv("PATH", t.TempDir())
	if got := systemState(); got != "" {
		t.Errorf("system state %q without systemctl", got)
	}
}

func TestFlagUpRefusesNonHex(t *testing.T) {
	if flagUp("zz") || flagUp("") || !flagUp("0003") || flagUp("0002") {
		t.Error("route flags misread")
	}
}

// An abstract socket (a leading @) is addressed with a leading NUL, as the
// kernel names it.
func TestNotifyReadyAbstractSocket(t *testing.T) {
	old := notifyDial
	t.Cleanup(func() { notifyDial = old })
	var network, addr string
	notifyDial = func(n, a string) (net.Conn, error) {
		network, addr = n, a
		c, peer := net.Pipe()
		go func() {
			buf := make([]byte, 16)
			_, _ = peer.Read(buf)
			peer.Close()
		}()
		return c, nil
	}
	t.Setenv("NOTIFY_SOCKET", "@systemd/notify")
	if err := notifyReady(); err != nil {
		t.Fatal(err)
	}
	if network != "unixgram" || addr != "\x00systemd/notify" {
		t.Errorf("dialled %s %q", network, addr)
	}
}

func TestBuildIDOfAnUnreadableFile(t *testing.T) {
	if _, err := buildID(t.TempDir()); err == nil {
		t.Error("a directory had a build id")
	}
	if _, err := buildID(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a missing file had a build id")
	}
}

func TestCheckLogArgsNeedsAFile(t *testing.T) {
	if err := checkLogArgs("", strings.Repeat("ab", 32), "501"); err == nil || !strings.Contains(err.Error(), "names no file") {
		t.Errorf("err = %v", err)
	}
}

func TestEndpointAddrIsAPipe(t *testing.T) {
	a := endpointAddr(`\\.\pipe\noctis-broker`)
	if a.Network() != "pipe" || a.String() != `\\.\pipe\noctis-broker` {
		t.Errorf("%s %s", a.Network(), a)
	}
}
