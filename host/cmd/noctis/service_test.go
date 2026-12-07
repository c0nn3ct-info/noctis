package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"noctis/internal/app"
	"noctis/internal/service"
	"noctis/internal/testcore"
)

type cliProbe struct {
	lay      service.Layout
	disabled bool
}

func (p cliProbe) Layout() service.Layout { return p.lay }
func (p cliProbe) Disabled() bool         { return p.disabled }
func (p cliProbe) SiblingBuild() string   { return "" }
func (p cliProbe) Installed() bool {
	_, err := os.Stat(p.lay.Plist)
	return p.lay.Plist != "" && err == nil
}

// serviceCLI is a sandbox with a fake core beside a fake noctis-broker, the
// service looked for in a scratch root, and sudo recorded instead of run.
func serviceCLI(t *testing.T) (dir string, lay service.Layout, argv *[]string) {
	t.Helper()
	sandbox(t)
	dir = t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "noctis-broker"), []byte("broker"), 0o755)
	versionCore(t, filepath.Join(dir, "sing-box"), "sing-box version 1.13.13")
	t.Setenv("SINGBOX_BIN", testcore.Exe(filepath.Join(dir, "sing-box")))
	lay = service.DarwinLayout(t.TempDir())
	oldProbe, oldGOOS, oldExe, oldTerm, oldBroker := testService, serviceGOOS, serviceExe, termExec, testBroker
	t.Cleanup(func() {
		testService, serviceGOOS, serviceExe, termExec, testBroker = oldProbe, oldGOOS, oldExe, oldTerm, oldBroker
	})
	testService = cliProbe{lay: lay}
	testBroker = nil
	serviceGOOS = "darwin"
	serviceExe = func() (string, error) { return filepath.Join(dir, "noctis"), nil }
	argv = &[]string{}
	termExec = func(a []string) error { *argv = a; return nil }
	return dir, lay, argv
}

func TestServiceInstallRunsSudoWithTheRightArgs(t *testing.T) {
	dir, _, argv := serviceCLI(t)
	out, errw, code := exec(t, "service", "install")
	if code != exitError { // the scratch service never answers, so status after is not running
		t.Logf("exit %d", code)
	}
	want := []string{"sudo", filepath.Join(dir, "noctis-broker"), "install", "--version", app.Version,
		"--owner", strconv.Itoa(os.Getuid()), "--core", testcore.Exe(filepath.Join(dir, "sing-box")), "--core-version", "1.13.13"}
	if strings.Join(*argv, " ") != strings.Join(want, " ") {
		t.Fatalf("sudo argv = %q\nwant      %q", *argv, want)
	}
	if !strings.Contains(filepath.ToSlash(out+errw), "/usr/local/libexec/noctis") || !strings.Contains(out+errw, "not installed") {
		t.Errorf("out %q err %q", out, errw)
	}
}

func TestServiceInstallFlagsOverride(t *testing.T) {
	_, _, argv := serviceCLI(t)
	other := filepath.Join(t.TempDir(), "nb")
	_ = os.WriteFile(other, nil, 0o755)
	exec(t, "service", "install", "--broker", other)
	if len(*argv) < 2 || (*argv)[1] != other {
		t.Fatalf("argv = %q", *argv)
	}
}

func TestServiceInstallRefusals(t *testing.T) {
	dir, _, argv := serviceCLI(t)
	versionCore(t, filepath.Join(dir, "sing-box"), "sing-box version 1.14.0")
	_, errw, code := exec(t, "service", "install")
	if code != exitUnsupported || !strings.Contains(errw, "1.14.0") || len(*argv) != 0 {
		t.Fatalf("exit %d err %q argv %q", code, errw, *argv)
	}
	_ = os.Remove(filepath.Join(dir, "noctis-broker"))
	if _, errw, code := exec(t, "service", "install"); code == exitOK || !strings.Contains(errw, "noctis-broker") {
		t.Fatalf("no broker: exit %d err %q", code, errw)
	}
	termExec = func([]string) error { return errors.New("sudo: a password is required") }
	_ = os.WriteFile(filepath.Join(dir, "noctis-broker"), nil, 0o755)
	versionCore(t, filepath.Join(dir, "sing-box"), "sing-box version 1.13.13")
	if _, errw, code := exec(t, "service", "install"); code != exitOperation || !strings.Contains(errw, "password") {
		t.Fatalf("sudo failure: exit %d err %q", code, errw)
	}
}

func TestServiceInstallOnLinux(t *testing.T) {
	_, _, argv := serviceCLI(t)
	serviceGOOS = "linux"
	exec(t, "service", "install")
	if len(*argv) < 3 || (*argv)[0] != "sudo" || (*argv)[2] != "install" {
		t.Fatalf("sudo argv = %q", *argv)
	}
	*argv = nil
	serviceGOOS = "freebsd"
	for _, verb := range []string{"install", "uninstall"} {
		if _, errw, code := exec(t, "service", verb); code != exitUnsupported || !strings.Contains(errw, "not available on freebsd") || len(*argv) != 0 {
			t.Fatalf("%s: exit %d err %q", verb, code, errw)
		}
	}
}

func TestServiceUninstallUsesTheReceiptsBroker(t *testing.T) {
	_, lay, argv := serviceCLI(t)
	vdir := filepath.Join(lay.Libexec, "1.7.0-ba7816bf8f01")
	_ = os.MkdirAll(vdir, 0o755)
	_ = os.WriteFile(filepath.Join(vdir, "noctis-broker"), nil, 0o755)
	_ = service.Receipt{Dir: vdir}.Save(lay.Receipt)
	if _, errw, code := exec(t, "service", "uninstall"); code != exitOK {
		t.Fatalf("exit %d err %q", code, errw)
	}
	if strings.Join(*argv, " ") != "sudo "+filepath.Join(vdir, "noctis-broker")+" uninstall" {
		t.Fatalf("argv = %q", *argv)
	}
	// No receipt: the broker beside noctis does it.
	_ = os.Remove(lay.Receipt)
	exec(t, "service", "uninstall")
	if filepath.Base((*argv)[1]) != "noctis-broker" || strings.HasPrefix((*argv)[1], lay.Libexec) {
		t.Fatalf("argv = %q", *argv)
	}
}

func TestServiceStatusJSON(t *testing.T) {
	serviceCLI(t)
	out, _, code := exec(t, "service", "status", "--json")
	var st app.ServiceStatus
	if err := json.Unmarshal([]byte(out), &st); err != nil || st.State != app.ServiceAbsent || code != exitError {
		t.Fatalf("exit %d out %q (%v)", code, out, err)
	}
}

func TestServiceStatusExitCode(t *testing.T) {
	_, lay, _ := serviceCLI(t)
	out, _, code := exec(t, "service", "status")
	if code != exitError || !strings.Contains(out, "not installed") {
		t.Fatalf("absent: exit %d out %q", code, out)
	}
	_ = os.MkdirAll(filepath.Dir(lay.Plist), 0o755)
	_ = os.WriteFile(lay.Plist, nil, 0o644)
	testService = cliProbe{lay: lay, disabled: true}
	if out, _, code := exec(t, "service", "status"); code != exitError || !strings.Contains(out, "Login Items") {
		t.Fatalf("disabled: exit %d out %q", code, out)
	}
	testBroker = newTUNBroker()
	testService = cliProbe{lay: lay}
	if out, _, code := exec(t, "service", "status"); code != exitOK {
		t.Fatalf("running: exit %d out %q", code, out)
	}
}

func TestServiceVerbs(t *testing.T) {
	serviceCLI(t)
	if _, _, code := exec(t, "service"); code != exitUsage {
		t.Errorf("no verb: exit %d", code)
	}
	if _, _, code := exec(t, "service", "restart"); code != exitUsage {
		t.Errorf("unknown verb: exit %d", code)
	}
}

func TestServiceArgumentErrors(t *testing.T) {
	serviceCLI(t)
	for _, args := range [][]string{
		{"service", "status", "extra"}, {"service", "uninstall", "extra"}, {"service", "install", "extra"},
		{"service", "--nope"},
	} {
		if _, _, code := exec(t, args...); code != exitUsage {
			t.Errorf("%q: exit %d", args, code)
		}
	}
	serviceExe = func() (string, error) { return "", errors.New("no executable") }
	for _, verb := range []string{"install", "uninstall"} {
		if _, errw, code := exec(t, "service", verb); code == exitOK || !strings.Contains(errw, "no executable") {
			t.Errorf("%s: exit %d err %q", verb, code, errw)
		}
	}
}

func TestServiceInstallCoreProblems(t *testing.T) {
	serviceCLI(t)
	if _, _, code := exec(t, "service", "install", "--core", filepath.Join(t.TempDir(), "none")); code == exitOK {
		t.Error("a missing core installed")
	}
	t.Setenv("SINGBOX_BIN", filepath.Join(t.TempDir(), "none"))
	t.Setenv("PATH", t.TempDir())
	if _, _, code := exec(t, "service", "install"); code == exitOK {
		t.Error("no core at all installed")
	}
}

func TestServiceUninstallSudoFails(t *testing.T) {
	serviceCLI(t)
	termExec = func([]string) error { return errors.New("sudo: 3 incorrect password attempts") }
	if _, errw, code := exec(t, "service", "uninstall"); code != exitOperation || !strings.Contains(errw, "incorrect") {
		t.Fatalf("exit %d err %q", code, errw)
	}
}
