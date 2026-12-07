package tun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"noctis/internal/privileged"
)

// These run on the Windows VM, elevated where they say so.

// The helper modes of this test binary, chosen by environment: a stand-in core
// that exits 0 on CTRL_BREAK, one that ignores it and keeps a child of its own,
// and the child.
const (
	helperEnv      = "NOCTIS_W5_HELPER"
	detachedEnv    = "NOCTIS_W5_DETACHED"
	grandchildFile = "grandchild.pid"
)

func TestHelperCore(t *testing.T) {
	switch os.Getenv(helperEnv) {
	case "polite":
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		// Ready only now: a CTRL_BREAK before Notify would end the helper
		// with STATUS_CONTROL_C_EXIT, not the exit 0 the test waits for.
		_ = os.WriteFile(os.Getenv("NOCTIS_W5_READYFILE"), nil, 0o600)
		<-c
		os.Exit(0)
	case "stubborn":
		// Notified and never read: the runtime reports the event handled. An
		// ignored signal would fall through to the default handler, which ends
		// the process.
		signal.Notify(make(chan os.Signal, 1), os.Interrupt)
		child := exec.Command(os.Args[0], "-test.run=^TestHelperCore$")
		child.Env = append(os.Environ(), helperEnv+"=sleep")
		if err := child.Start(); err != nil {
			os.Exit(3)
		}
		_ = os.WriteFile(os.Getenv("NOCTIS_W5_PIDFILE"), []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		time.Sleep(time.Hour)
		os.Exit(4)
	case "sleep":
		time.Sleep(time.Hour)
		os.Exit(5)
	default:
		t.Skip("a helper process for the capture tests")
	}
}

// testExe is this test binary's absolute path, as the system records its image.
func testExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// helperCapture is a capture over this binary in a helper mode, with the
// launch flags and the job of the real one; only the digest check and the
// route probe are stood in for.
func helperCapture(t *testing.T, mode string) (*capture, *fakeProbe) {
	t.Helper()
	probe := &fakeProbe{ifaces: []string{"Ethernet"}, via: "Ethernet"}
	dir := t.TempDir()
	start := func(cmd *exec.Cmd) error {
		// The core's arguments mean nothing to a test binary.
		cmd.Args = []string{cmd.Path, "-test.run=^TestHelperCore$"}
		ready := filepath.Join(dir, "ready")
		cmd.Env = append(os.Environ(), helperEnv+"="+mode, "NOCTIS_W5_PIDFILE="+filepath.Join(dir, grandchildFile),
			"NOCTIS_W5_READYFILE="+ready)
		if err := cmd.Start(); err != nil {
			return err
		}
		// The real core is ready once its adapter is up, long after it set
		// its handler (sing-box's run calls signal.Notify first); the stand-in
		// is ready once it says so.
		for deadline := time.Now().Add(10 * time.Second); mode == "polite"; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(ready); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("the helper never became ready")
			}
		}
		probe.set(func(p *fakeProbe) { p.ifaces = append(p.ifaces, CaptureIface); p.via = CaptureIface })
		return nil
	}
	c := NewCapture(testExe(t), strings.Repeat("0", 64), 0, 0, dir, probe, start).(*capture)
	c.verify = func(string, string) error { return nil }
	if flags := func() uint32 {
		cmd := exec.Command("x")
		launchAttrs(cmd)
		return cmd.SysProcAttr.CreationFlags
	}(); flags != windows.CREATE_NO_WINDOW|windows.CREATE_NEW_PROCESS_GROUP {
		t.Fatalf("launch flags %#x", flags)
	}
	return c, probe
}

// The polite stop needs a process without a console, as the service is; a test
// run from a terminal has one, so the test runs itself again detached.
func TestCapturePoliteStop(t *testing.T) {
	if os.Getenv(detachedEnv) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCapturePoliteStop$", "-test.v", "-test.count=1")
		cmd.Env = append(os.Environ(), detachedEnv+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: TestCapturePoliteStop") {
			t.Fatalf("detached run: %v\n%s", err, out)
		}
		return
	}
	c, _ := helperCapture(t, "polite")
	if _, err := c.Start([]byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if coreJobs.get(c.running()) == nil {
		t.Fatal("the core is in no job")
	}
	began := time.Now()
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took >= stopGrace {
		t.Fatalf("the stop took %s: it was the kill, not CTRL_BREAK", took)
	}
	if err := <-c.Exited(); err != nil {
		t.Fatalf("the core did not exit 0: %v", err)
	}
	if coreJobs.get(c.running()) != nil {
		t.Fatal("the reaped core's job is still held")
	}
}

// A core that ignores the stop is killed with its job, and what it spawned
// goes with it.
func TestCaptureForcedStop(t *testing.T) {
	old := stopGrace
	stopGrace = 500 * time.Millisecond
	t.Cleanup(func() { stopGrace = old })
	c, _ := helperCapture(t, "stubborn")
	if _, err := c.Start([]byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	var grandchild int
	for deadline := time.Now().Add(10 * time.Second); grandchild == 0; {
		b, _ := os.ReadFile(filepath.Join(c.dir, grandchildFile))
		grandchild, _ = strconv.Atoi(string(b))
		if time.Now().After(deadline) {
			t.Fatal("the helper never named its child")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := <-c.Exited(); err == nil {
		t.Fatal("a terminated core exited 0")
	}
	for deadline := time.Now().Add(5 * time.Second); processRunning(grandchild); {
		if time.Now().After(deadline) {
			killPid(grandchild)
			t.Fatal("the core's child outlived its job")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestProcessRunning(t *testing.T) {
	if !processRunning(os.Getpid()) || !procAlive(&os.Process{Pid: os.Getpid()}) {
		t.Fatal("this process is not running")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if processRunning(cmd.Process.Pid) {
		t.Fatal("an exited process is running")
	}
}

func TestProcessListFindsAnOrphan(t *testing.T) {
	dir := t.TempDir()
	// "--" ends the test binary's flags; the sweep reads the -D after it.
	cmd := exec.Command(testExe(t), "-test.run=^TestHelperCore$", "--", "-D", dir)
	cmd.Env = append(os.Environ(), helperEnv+"=sleep")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	out, _, err := psRunner()(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	pids, err := orphansFromJSON(out, testExe(t), dir, 0)
	if err != nil || fmt.Sprint(pids) != fmt.Sprint([]int{cmd.Process.Pid}) {
		t.Fatalf("pids %v err %v", pids, err)
	}
	killPid(cmd.Process.Pid)
	for deadline := time.Now().Add(5 * time.Second); pidAlive(cmd.Process.Pid); {
		if time.Now().After(deadline) {
			t.Fatal("the orphan survived its kill")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestDNSFlusherRuns(t *testing.T) {
	if err := NewDNSFlusher()(); err != nil {
		t.Fatal(err)
	}
	if err := ipconfigFlushDNS(); err != nil {
		t.Fatalf("the fallback: %v", err)
	}
}

func TestBootIDStable(t *testing.T) {
	read := NewBootID()
	a, b := read(), read()
	if a == "" || a != b {
		t.Fatalf("boot id %q then %q", a, b)
	}
	_, ok := readBootID()
	t.Logf("boot id %q (BootId value present: %v)", a, ok)
}

func TestRouteProbeReadsTheMachine(t *testing.T) {
	p := NewRouteProbe()
	names, err := p.Interfaces()
	if err != nil || len(names) == 0 {
		t.Fatalf("interfaces %v err %v", names, err)
	}
	via, err := p.DefaultVia()
	if err != nil {
		t.Skipf("no default route on this machine: %v", err)
	}
	if !p.Exists(via) {
		t.Fatalf("%q carries the default route but is not listed in %v", via, names)
	}
	if p.IsCapture(via, false) {
		t.Fatalf("%q was taken for the capture", via)
	}
}

func TestRoutesCleanerWithoutTheAdapter(t *testing.T) {
	if NewRouteProbe().Exists(CaptureIface) {
		t.Skip(CaptureIface + " exists on this machine")
	}
	if err := NewRoutesCleaner()(); err != nil {
		t.Fatal(err)
	}
	rows, err := listRoutes()
	if err != nil || len(rows) == 0 {
		t.Fatalf("routes %d err %v", len(rows), err)
	}
}

func digestOf(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyCoreRefusesAUserWritableCore(t *testing.T) {
	core := filepath.Join(t.TempDir(), "sing-box.exe")
	copyFile(t, os.Args[0], core)
	if err := VerifyCore(core, digestOf(t, core)); err == nil {
		t.Fatal("a core in a temp directory was trusted")
	} else {
		t.Log(err)
	}
}

// A core under Program Files, in a directory secured like the state directory,
// is trusted; the same file with another digest is not.
func TestVerifyCoreAcceptsASecuredCore(t *testing.T) {
	elevated(t)
	dir := filepath.Join(os.Getenv("ProgramFiles"), fmt.Sprintf("noctis-w5-test-%d", os.Getpid()))
	if err := privileged.SecureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	core := filepath.Join(dir, "sing-box.exe")
	copyFile(t, os.Args[0], core)
	digest := digestOf(t, core)
	if err := VerifyCore(core, digest); err != nil {
		t.Fatal(err)
	}
	if err := VerifyCore(core, strings.Repeat("0", 64)); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("a wrong digest: %v", err)
	}
	// Users given Modify on the core: refused.
	if out, err := exec.Command("icacls", core, "/grant", "*S-1-5-32-545:(M)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v\n%s", err, out)
	}
	if err := VerifyCore(core, digest); err == nil || !strings.Contains(err.Error(), "S-1-5-32-545") {
		t.Fatalf("a core users may modify: %v", err)
	}
}

func TestEnsureCaptureDir(t *testing.T) {
	elevated(t)
	dir := filepath.Join(t.TempDir(), "capture")
	for i := 0; i < 2; i++ {
		if err := EnsureCaptureDir(dir, 0); err != nil {
			t.Fatal(err)
		}
		info, err := privileged.StatStateDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := privileged.CheckStateDir(info); err != nil {
			t.Fatalf("pass %d: %v", i, err)
		}
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureCaptureDir(file, 0); err == nil {
		t.Fatal("a file was taken for the capture directory")
	}
}

// Review H2: the filter exempts the core by its image path, so a core the
// users may run is refused even when nobody but the administrators may write
// it. The installer's own descriptor passes.
func TestVerifyCoreRefusesACoreUsersMayRun(t *testing.T) {
	elevated(t)
	dir := filepath.Join(os.Getenv("ProgramFiles"), fmt.Sprintf("noctis-f2-test-%d", os.Getpid()))
	if err := privileged.SecureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	core := filepath.Join(dir, "sing-box.exe")
	copyFile(t, os.Args[0], core)
	if err := privileged.SetProtectedDACL(core, "D:P(A;;GA;;;SY)(A;;GA;;;BA)"); err != nil {
		t.Fatal(err)
	}
	digest := digestOf(t, core)
	if err := VerifyCore(core, digest); err != nil {
		t.Fatalf("the installer's descriptor: %v", err)
	}
	if out, err := exec.Command("icacls", core, "/grant", "*S-1-5-32-545:(RX)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v\n%s", err, out)
	}
	if err := VerifyCore(core, digest); err == nil || !strings.Contains(err.Error(), "execute") {
		t.Fatalf("a core users may run: %v", err)
	}
}

// A real sing-box, started and stopped the way the broker does it (verified
// core, hidden console and process group, job, a parent with no console of its
// own), leaves on the polite stop: it exits 0 within the grace period and
// removes its Wintun adapter and its routes itself. Opt-in: set
// NOCTIS_TEST_SINGBOX to a sing-box.exe. The capture takes the default route
// while it runs; 10/8 and 192.168/16 stay off it, so a management session over
// a VM's NAT or a LAN survives.
func TestCapturePoliteStopRealCore(t *testing.T) {
	src := os.Getenv("NOCTIS_TEST_SINGBOX")
	if src == "" {
		t.Skip("set NOCTIS_TEST_SINGBOX to a sing-box.exe")
	}
	elevated(t)
	if os.Getenv(detachedEnv) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCapturePoliteStopRealCore$", "-test.v", "-test.count=1")
		cmd.Env = append(os.Environ(), detachedEnv+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
		out, err := cmd.CombinedOutput()
		t.Logf("detached run:\n%s", out)
		if err != nil || !strings.Contains(string(out), "--- PASS: TestCapturePoliteStopRealCore") {
			t.Fatalf("detached run: %v", err)
		}
		return
	}
	probe := NewRouteProbe()
	if probe.Exists(CaptureIface) {
		t.Fatalf("%s exists before the test", CaptureIface)
	}
	dir := filepath.Join(os.Getenv("ProgramFiles"), fmt.Sprintf("noctis-t1-test-%d", os.Getpid()))
	if err := privileged.SecureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	// The core's image stays locked for a moment after it exits (seen on the
	// VM: a RemoveAll at once left sing-box.exe behind), so the removal is
	// retried before it is reported.
	t.Cleanup(func() {
		var err error
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if err = os.RemoveAll(dir); err == nil || time.Now().After(deadline) {
				break
			}
		}
		if err != nil {
			t.Errorf("removing the test directory: %v", err)
		}
	})
	core := filepath.Join(dir, "sing-box.exe")
	copyFile(t, src, core)
	if err := privileged.SetProtectedDACL(core, "D:P(A;;GA;;;SY)(A;;GA;;;BA)"); err != nil {
		t.Fatal(err)
	}
	cfg, err := os.ReadFile(filepath.Join("testdata", "capture-block-respect-rules-windows.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg = []byte(strings.Replace(string(cfg), `"auto_route": true,`,
		`"auto_route": true, "route_exclude_address": ["10.0.0.0/8", "192.168.0.0/16"],`, 1))
	capDir := filepath.Join(dir, "capture")
	if err := EnsureCaptureDir(capDir, 0); err != nil {
		t.Fatal(err)
	}
	c := NewCapture(core, digestOf(t, core), 0, 0, capDir, nil, nil).(*capture)
	iface, err := c.Start(cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, c.Log())
	}
	luid, err := aliasToLUID(iface)
	if err != nil {
		_ = c.kill()
		t.Fatal(err)
	}
	onCapture := func() (n int) {
		rows, err := listRoutes()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.LUID == luid {
				n++
			}
		}
		return n
	}
	t.Logf("%s up (luid %d) with %d routes", iface, luid, onCapture())
	began := time.Now()
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	took := time.Since(began)
	t.Logf("stopped in %s; the core's log:\n%s", took, c.Log())
	if took >= stopGrace {
		t.Fatalf("the stop took %s: it was the kill, not CTRL_BREAK", took)
	}
	if err := <-c.Exited(); err != nil {
		t.Fatalf("the core did not exit 0: %v", err)
	}
	exited := time.Now()
	for probe.Exists(CaptureIface) || onCapture() != 0 {
		if time.Since(exited) > 10*time.Second {
			t.Fatalf("%s or its routes outlived the core by 10s", CaptureIface)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("the adapter and its routes went %s after the reap", time.Since(exited))
	if n := onCapture(); n != 0 {
		t.Fatalf("%d routes on the capture's LUID outlived the core", n)
	}
}
