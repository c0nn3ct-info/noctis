package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"noctis/internal/app"
	"noctis/internal/service"
	"noctis/internal/testcore"
)

// fakeElevation is UAC: an elevated token or not, the user's SID, and a
// runas that records what it was asked and plays the broker's part by
// writing its output into the --log file.
type fakeElevation struct {
	elevated bool
	sid      string
	sidErr   error
	runErr   error
	code     uint32
	output   string
	program  string
	args     []string
	runs     int
	// seen is the program's content when it ran, to prove a copy was run.
	seen string
	// refuse plays a broker whose log failed its checks: nothing is written.
	refuse bool
	// logHead is the --log file's content when the broker started.
	logHead string
}

func (f *fakeElevation) Elevated() (bool, error)  { return f.elevated, nil }
func (f *fakeElevation) UserSID() (string, error) { return f.sid, f.sidErr }
func (f *fakeElevation) RunAs(program string, args []string) (uint32, error) {
	f.runs++
	f.program, f.args = program, args
	b, _ := os.ReadFile(program)
	f.seen = string(b)
	if f.runErr != nil {
		return 0, f.runErr
	}
	log, token := flagValue(args, "--log"), flagValue(args, "--log-token")
	if log != "" {
		b, err := os.ReadFile(log)
		if err != nil {
			return 0, err
		}
		f.logHead = string(b)
		// The broker appends only to the file that starts with its token.
		if !f.refuse && string(b) == token+"\n" {
			lf, err := os.OpenFile(log, os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				return 0, err
			}
			_, _ = lf.WriteString(f.output)
			_ = lf.Close()
		}
	}
	return f.code, nil
}

func flagValue(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// windowsCLI is serviceCLI as a Windows machine: noctis-broker.exe beside
// noctis.exe, the Windows layout under a scratch root, and UAC faked.
func windowsCLI(t *testing.T) (dir string, lay service.Layout, argv *[]string, uac *fakeElevation) {
	t.Helper()
	dir, _, argv = serviceCLI(t)
	_ = os.WriteFile(filepath.Join(dir, "noctis-broker.exe"), []byte("sibling broker"), 0o755)
	lay = service.WindowsLayout(t.TempDir())
	testService = cliProbe{lay: lay}
	serviceGOOS = "windows"
	serviceExe = func() (string, error) { return filepath.Join(dir, "noctis.exe"), nil }
	uac = &fakeElevation{sid: "S-1-5-21-1-2-3-1001"}
	old := winElevate
	t.Cleanup(func() { winElevate = old })
	winElevate = uac
	return dir, lay, argv, uac
}

func TestBesideNoctisOnWindows(t *testing.T) {
	dir, _, _, _ := windowsCLI(t)
	if p, err := besideNoctis("noctis-broker"); err != nil || p != filepath.Join(dir, "noctis-broker.exe") {
		t.Fatalf("besideNoctis = %q, %v", p, err)
	}
	serviceGOOS = "darwin"
	if p, _ := besideNoctis("noctis-broker"); p != filepath.Join(dir, "noctis-broker") {
		t.Fatalf("besideNoctis on darwin = %q", p)
	}
}

// Not elevated: the broker is run through UAC with the user's SID as the
// owner, its output comes back through the log file and is printed here.
func TestWindowsInstallThroughUAC(t *testing.T) {
	dir, _, argv, uac := windowsCLI(t)
	uac.output = "installed C:\\Program Files\\Noctis\\1.8.0-abc (owners [S-1-5-21-1-2-3-1001])\n"
	out, errw, _ := exec(t, "service", "install")
	if len(*argv) != 0 {
		t.Fatalf("something ran on the terminal: %q", *argv)
	}
	if uac.runs != 1 || uac.program != filepath.Join(dir, "noctis-broker.exe") {
		t.Fatalf("runas %d times, program %q", uac.runs, uac.program)
	}
	want := []string{"install", "--version", app.Version, "--owner", "S-1-5-21-1-2-3-1001",
		"--core", testcore.Exe(filepath.Join(dir, "sing-box")), "--core-version", "1.13.13", "--log"}
	if len(uac.args) != len(want)+3 || strings.Join(uac.args[:len(want)], " ") != strings.Join(want, " ") ||
		uac.args[len(want)+1] != "--log-token" {
		t.Fatalf("args = %q\nwant  %q <log> --log-token <token>", uac.args, want)
	}
	// The file the broker found holds a fresh 32-byte token and nothing else.
	token := uac.args[len(want)+2]
	if len(token) != 64 || strings.Trim(token, "0123456789abcdef") != "" || uac.logHead != token+"\n" {
		t.Fatalf("token %q, log %q", token, uac.logHead)
	}
	if _, err := os.Stat(uac.args[len(want)]); !os.IsNotExist(err) {
		t.Errorf("the log file was left behind: %v", err)
	}
	if strings.Contains(out+errw, token) {
		t.Errorf("the token was printed: %q %q", out, errw)
	}
	if !strings.Contains(out, "owners [S-1-5-21-1-2-3-1001]") {
		t.Errorf("the broker's output was not printed: out %q err %q", out, errw)
	}
	if !strings.Contains(out, "administrator approval") || strings.Contains(out+errw, "sudo") {
		t.Errorf("out %q", out)
	}
	// Each run has a token of its own.
	exec(t, "service", "install")
	if uac.args[len(want)+2] == token {
		t.Error("two runs had the same token")
	}
}

// A log the broker refused (it failed a check of the handle) holds the token
// alone: the output is said to be unavailable, and the exit code still counts.
func TestWindowsRefusedLogSaysTheOutputIsUnavailable(t *testing.T) {
	_, _, _, uac := windowsCLI(t)
	uac.refuse, uac.output = true, "installed\n"
	out, errw, code := exec(t, "service", "install")
	if !strings.Contains(errw, "output is unavailable") || strings.Contains(out+errw, "installed\n") {
		t.Fatalf("exit %d out %q err %q", code, out, errw)
	}
	uac.code = 5
	if _, errw, code := exec(t, "service", "install"); code != 5 || !strings.Contains(errw, "code 5; its output is unavailable") {
		t.Fatalf("exit %d err %q", code, errw)
	}
}

// Elevated already: no prompt, the broker runs on this console directly.
func TestWindowsInstallElevatedRunsDirectly(t *testing.T) {
	dir, _, argv, uac := windowsCLI(t)
	uac.elevated = true
	exec(t, "service", "install")
	if uac.runs != 0 {
		t.Fatal("an elevated install went through UAC")
	}
	want := []string{filepath.Join(dir, "noctis-broker.exe"), "install", "--version", app.Version,
		"--owner", "S-1-5-21-1-2-3-1001", "--core", testcore.Exe(filepath.Join(dir, "sing-box")), "--core-version", "1.13.13"}
	if strings.Join(*argv, " ") != strings.Join(want, " ") {
		t.Fatalf("argv = %q\nwant %q", *argv, want)
	}
	termExec = func([]string) error { return errors.New("exit status 1") }
	if _, _, code := exec(t, "service", "install"); code != exitOperation {
		t.Fatalf("a failed elevated install exits %d", code)
	}
}

func TestWindowsInstallCancelledAndFailed(t *testing.T) {
	_, _, _, uac := windowsCLI(t)
	uac.runErr = errElevationCancelled
	_, errw, code := exec(t, "service", "install")
	if code != exitOperation || !strings.Contains(errw, "declined") || strings.Count(strings.TrimSpace(errw), "\n") != 0 {
		t.Fatalf("cancelled: exit %d err %q", code, errw)
	}

	// The broker failed: its own words are printed and its code is ours.
	uac.runErr, uac.code, uac.output = nil, 3, "noctis-broker: the capture is active\n"
	out, errw, code := exec(t, "service", "install")
	if code != 3 || !strings.Contains(out+errw, "the capture is active") {
		t.Fatalf("failed: exit %d out %q err %q", code, out, errw)
	}
	// Nothing in the log: the code alone is said.
	uac.output = ""
	if _, errw, code := exec(t, "service", "install"); code != 3 || !strings.Contains(errw, "code 3") {
		t.Fatalf("silent failure: exit %d err %q", code, errw)
	}

	uac.sidErr = errors.New("no token")
	if _, errw, code := exec(t, "service", "install"); code == exitOK || !strings.Contains(errw, "no token") {
		t.Fatalf("no SID: exit %d err %q", code, errw)
	}
}

// Uninstall elevates the installed build where it was installed, a path only
// administrators can write; nothing is copied to the user's temp folder, where
// it could be swapped between the copy and the approval.
func TestWindowsUninstallElevatesTheInstalledBroker(t *testing.T) {
	_, lay, _, uac := windowsCLI(t)
	vdir := filepath.Join(lay.Libexec, "1.7.0-ba7816bf8f01")
	_ = os.MkdirAll(vdir, 0o755)
	_ = os.WriteFile(filepath.Join(vdir, "noctis-broker.exe"), []byte("installed broker"), 0o755)
	_ = os.WriteFile(filepath.Join(lay.Libexec, "noctis-broker.exe"), []byte("unblock copy"), 0o755)
	_ = service.Receipt{Dir: vdir}.Save(lay.Receipt)
	out, errw, code := exec(t, "service", "uninstall")
	if code != exitOK {
		t.Fatalf("exit %d out %q err %q", code, out, errw)
	}
	if uac.program != filepath.Join(vdir, "noctis-broker.exe") || uac.seen != "installed broker" {
		t.Fatalf("ran %q (%q)", uac.program, uac.seen)
	}
	// --owner names the user whose file the log must be.
	if len(uac.args) != 7 || strings.Join(uac.args[:4], " ") != "uninstall --owner S-1-5-21-1-2-3-1001 --log" ||
		uac.args[5] != "--log-token" {
		t.Fatalf("args %q", uac.args)
	}
	if _, err := os.Stat(uac.program); err != nil {
		t.Errorf("the installed broker was touched: %v", err)
	}
	if !strings.Contains(out, "administrator approval") {
		t.Errorf("out %q", out)
	}
	// --force goes through to the broker.
	exec(t, "service", "uninstall", "--force")
	if len(uac.args) != 8 || uac.args[3] != "--force" {
		t.Fatalf("args with --force %q", uac.args)
	}
	// No receipt: the unblock copy is the installed broker too.
	_ = os.Remove(lay.Receipt)
	exec(t, "service", "uninstall")
	if uac.program != filepath.Join(lay.Libexec, "noctis-broker.exe") {
		t.Fatalf("ran %q (%q)", uac.program, uac.seen)
	}
	// Nothing installed: the broker beside noctis.exe.
	_ = os.RemoveAll(lay.Libexec)
	exec(t, "service", "uninstall")
	if uac.seen != "sibling broker" {
		t.Fatalf("ran %q (%q)", uac.program, uac.seen)
	}
}

// --force is a Windows flag: elsewhere the broker has no such check to skip.
func TestUninstallForceIsWindowsOnly(t *testing.T) {
	windowsCLI(t)
	serviceGOOS = "darwin"
	if _, _, code := exec(t, "service", "uninstall", "--force"); code != exitUsage {
		t.Fatalf("darwin accepted --force: exit %d", code)
	}
	if _, _, code := exec(t, "service", "install", "--force"); code != exitUsage {
		t.Fatalf("darwin accepted install --force: exit %d", code)
	}
}

// An upgrade that cannot show the running service idle is refused by the
// broker; --force goes through to it (review H1).
func TestWindowsInstallForceGoesToTheBroker(t *testing.T) {
	_, _, _, uac := windowsCLI(t)
	exec(t, "service", "install", "--force")
	if flagValue(uac.args, "--core-version") != "1.13.13" || uac.args[9] != "--force" {
		t.Fatalf("args %q", uac.args)
	}
}

// Install runs the broker beside noctis, the source of the install, where it
// is, even when that is the unblock copy inside %ProgramFiles%\Noctis.
func TestWindowsInstallRunsTheSiblingWhereItIs(t *testing.T) {
	_, lay, _, uac := windowsCLI(t)
	_ = os.MkdirAll(lay.Libexec, 0o755)
	_ = os.WriteFile(filepath.Join(lay.Libexec, "noctis-broker.exe"), []byte("unblock copy"), 0o755)
	serviceExe = func() (string, error) { return filepath.Join(lay.Libexec, "noctis.exe"), nil }
	exec(t, "service", "install")
	if uac.seen != "unblock copy" || uac.program != filepath.Join(lay.Libexec, "noctis-broker.exe") {
		t.Fatalf("ran %q (%q)", uac.program, uac.seen)
	}
}
