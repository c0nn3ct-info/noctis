//go:build unix

package tun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// helperEnv makes the test binary act as the capture core: TestMain sees it and
// runs the named behaviour instead of the tests, so Exited, Stop and the kill
// paths run against a real child.
const helperEnv = "NOCTIS_CAPTURE_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		os.Exit(helperMain(mode))
	}
	os.Exit(m.Run())
}

func helperMain(mode string) int {
	if mode == "orphan" {
		// What a core might spawn: a process in its group that outlives it
		// and ignores SIGTERM.
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(time.Minute)
		return 0
	}
	if mode == "spawn" || mode == "spawn-exit" {
		exe, _ := os.Executable()
		gc := exec.Command(exe)
		gc.Env = append(os.Environ(), helperEnv+"=orphan")
		if err := gc.Start(); err != nil {
			return 2
		}
		fmt.Printf("grandchild %d\n", gc.Process.Pid)
	}
	// The core is run as `<binary> run -c <file> -D <dir>`; refuse anything else
	// so a wrong command line fails the readiness test rather than passing it.
	a := os.Args[1:]
	if len(a) != 5 || a[0] != "run" || a[1] != "-c" || a[3] != "-D" || filepath.Dir(a[2]) != a[4] {
		fmt.Fprintln(os.Stderr, "bad args", a)
		return 2
	}
	b, err := os.ReadFile(a[2])
	if err != nil || string(b) != `{"cfg":1}` {
		fmt.Fprintln(os.Stderr, "bad config", err)
		return 2
	}
	fmt.Println("core started \x1b[31mred\x1b[0m")
	fmt.Fprintln(os.Stderr, "stderr line")
	switch mode {
	case "exit3":
		return 3
	case "spawn-exit":
		// Up long enough to be ready, then gone by itself, its last words
		// written on the way out; the grandchild still holds the output.
		time.Sleep(300 * time.Millisecond)
		fmt.Println("last words")
		return 3
	case "ignore-term":
		signal.Ignore(syscall.SIGTERM)
	}
	time.Sleep(time.Minute)
	return 0
}

func helperBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// testCapture is newCapture with the core's verification passed: the test
// binary is not root's and has no pinned digest. Verification has tests of its
// own, through its seams.
func testCapture(t *testing.T, binary string, gid int, dir string, probe RouteProbe, start Starter, prepare func(*exec.Cmd)) *capture {
	t.Helper()
	pinDarwin(t)
	c := newCapture(binary, "", 0, gid, dir, probe, start, prepare)
	c.verify = func(string, string) error { return nil }
	return c
}

// startAs runs the child as the given helper mode, then applies after to the
// probe, so the route moves only once there is a process to own it.
func startAs(mode string, p *fakeProbe, after func(*fakeProbe)) Starter {
	return func(cmd *exec.Cmd) error {
		cmd.Env = append(os.Environ(), helperEnv+"="+mode)
		if err := cmd.Start(); err != nil {
			return err
		}
		if after != nil {
			p.set(after)
		}
		return nil
	}
}

// group puts the child in its own process group, as the darwin Cmd does, so a
// group signal reaches it without needing root.
func group(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func shorten(t *testing.T, ready, grace time.Duration) {
	t.Helper()
	oldR, oldP, oldG := readyTimeout, readyPoll, stopGrace
	readyTimeout, readyPoll, stopGrace = ready, 10*time.Millisecond, grace
	t.Cleanup(func() { readyTimeout, readyPoll, stopGrace = oldR, oldP, oldG })
}

func basicProbe() *fakeProbe {
	return &fakeProbe{ifaces: []string{"lo0", "en0", "utun0", "utun3"}, via: "en0"}
}

func moveTo(n string) func(*fakeProbe) {
	return func(p *fakeProbe) {
		p.ifaces = append(p.ifaces, n)
		p.via = n
	}
}

func cfgFile(dir string) string { return filepath.Join(dir, captureFile) }

func waitExited(t *testing.T, c Capture) error {
	t.Helper()
	select {
	case err, ok := <-c.Exited():
		if !ok {
			t.Fatal("Exited closed without a value")
		}
		if _, ok := <-c.Exited(); ok {
			t.Fatal("Exited sent a second value")
		}
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the child did not exit")
	}
	return nil
}

// waitLog waits until the child has written its lines, so a test that stops it
// knows it got that far.
func waitLog(t *testing.T, c Capture) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(c.Log(), "stderr line") {
		if time.Now().After(deadline) {
			t.Fatalf("no output: %q", c.Log())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func noFile(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(cfgFile(dir)); !os.IsNotExist(err) {
		t.Fatalf("config left behind: %v", err)
	}
	m, _ := filepath.Glob(filepath.Join(dir, captureFile+"*"))
	if len(m) != 0 {
		t.Fatalf("temp files left behind: %v", m)
	}
}

func TestCaptureReadyWhenRouteMoves(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("sleep", p, moveTo("utun7")), group)
	iface, err := c.Start([]byte(`{"cfg":1}`))
	if err != nil {
		t.Fatalf("%v; log %q", err, c.Log())
	}
	if iface != "utun7" {
		t.Fatalf("iface %q", iface)
	}
	fi, err := os.Stat(cfgFile(dir))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("config file: %v %v", fi, err)
	}
	if err := c.Healthy(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil {
		t.Fatal("a second Start was accepted")
	}
	waitLog(t, c)
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := waitExited(t, c); err == nil {
		t.Fatal("a terminated child reported a clean exit")
	}
	noFile(t, dir)
	if err := c.Stop(); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if err := c.Healthy(); err == nil {
		t.Fatal("healthy after Stop")
	}
	log := c.Log()
	if !strings.Contains(log, "core started red") || !strings.Contains(log, "stderr line") || strings.Contains(log, "\x1b") {
		t.Fatalf("log %q", log)
	}
}

func TestCaptureTimesOutAndKills(t *testing.T) {
	// The route never moves; and moving onto a utun that was there before start
	// is not readiness either.
	for name, after := range map[string]func(*fakeProbe){
		"no move":       nil,
		"existing utun": func(p *fakeProbe) { p.via = "utun3" },
		"not a utun":    moveTo("ipsec0"),
		"route error":   func(p *fakeProbe) { p.viaErr = errors.New("not in table") },
	} {
		t.Run(name, func(t *testing.T) {
			shorten(t, 200*time.Millisecond, time.Second)
			dir := t.TempDir()
			p := basicProbe()
			c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("ignore-term", p, after), group)
			if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil || !strings.Contains(err.Error(), "ready") {
				t.Fatalf("err %v", err)
			}
			// Start has already waited for the child: Exited holds its value now.
			select {
			case err := <-c.Exited():
				if err == nil {
					t.Fatal("a killed child reported a clean exit")
				}
			default:
				t.Fatal("Start returned with the child still running")
			}
			noFile(t, dir)
			if err := c.Stop(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCaptureExitBeforeReady(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("exit3", p, nil), group)
	start := time.Now()
	_, err := c.Start([]byte(`{"cfg":1}`))
	if err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("an early exit waited for the deadline")
	}
	var ee *exec.ExitError
	if err := waitExited(t, c); !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("exited %v", err)
	}
	noFile(t, dir)
	if err := c.Healthy(); err == nil {
		t.Fatal("healthy after an exit")
	}
}

func TestCaptureExitRacingTheRoute(t *testing.T) {
	// The route moves, but the process is gone by the time it is seen: not ready.
	shorten(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	p := basicProbe()
	start := func(cmd *exec.Cmd) error {
		cmd.Env = append(os.Environ(), helperEnv+"=exit3")
		if err := cmd.Start(); err != nil {
			return err
		}
		_, _ = cmd.Process.Wait() // reap here so the wait goroutine sees it at once
		p.set(moveTo("utun9"))
		return nil
	}
	for _, d := range []time.Duration{0, 100 * time.Millisecond} {
		p.set(func(p *fakeProbe) { p.ifaces, p.via, p.delay = []string{"lo0", "en0"}, "en0", d })
		c := testCapture(t, helperBinary(t), 4242, dir, p, start, group)
		if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil {
			t.Fatal("ready with no process")
		}
		waitExited(t, c)
	}
}

func TestCaptureStopDuringStart(t *testing.T) {
	// A Stop that lands between exec and the first readiness read is not lost.
	shorten(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	p := basicProbe()
	var c *capture
	run := startAs("sleep", p, moveTo("utun7"))
	c = testCapture(t, helperBinary(t), 4242, dir, p, func(cmd *exec.Cmd) error {
		if err := c.Stop(); err != nil {
			t.Error(err)
		}
		return run(cmd)
	}, group)
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("err %v", err)
	}
	waitExited(t, c)
	noFile(t, dir)
}

func TestCaptureStopEscalatesToKill(t *testing.T) {
	shorten(t, 5*time.Second, 200*time.Millisecond)
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("ignore-term", p, moveTo("utun8")), group)
	if _, err := c.Start([]byte(`{"cfg":1}`)); err != nil {
		t.Fatal(err)
	}
	// Give the child time to install its SIGTERM handler.
	waitLog(t, c)
	time.Sleep(50 * time.Millisecond)
	begin := time.Now()
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if time.Since(begin) < 150*time.Millisecond {
		t.Fatal("Stop did not wait out the grace period")
	}
	var ee *exec.ExitError
	err := waitExited(t, c)
	if !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("exited %v", err)
	}
	noFile(t, dir)
}

func TestCaptureSignalWithoutGroup(t *testing.T) {
	// Without its own process group the group signal finds no group, and the
	// process itself is signalled instead.
	shorten(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("sleep", p, moveTo("utun8")), nil)
	if _, err := c.Start([]byte(`{"cfg":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	waitExited(t, c)
}

func TestCaptureStopBeforeStart(t *testing.T) {
	c := testCapture(t, "/bin/false", 4242, t.TempDir(), basicProbe(), nil, nil)
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := c.Healthy(); err == nil {
		t.Fatal("healthy before Start")
	}
	if c.Log() != "" {
		t.Fatal("log before Start")
	}
}

func TestCaptureHealthyFailsWhenUtunGone(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("sleep", p, moveTo("utun7")), group)
	if _, err := c.Start([]byte(`{"cfg":1}`)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Stop() })
	if err := c.Healthy(); err != nil {
		t.Fatal(err)
	}
	p.set(func(p *fakeProbe) { p.ifaces = []string{"lo0", "en0"} })
	if err := c.Healthy(); err == nil || !strings.Contains(err.Error(), "utun7") {
		t.Fatalf("utun gone: %v", err)
	}
	p.set(func(p *fakeProbe) { p.ifaces = append(p.ifaces, "utun7"); p.via = "en0" })
	if err := c.Healthy(); err == nil || !strings.Contains(err.Error(), "en0") {
		t.Fatalf("route moved off: %v", err)
	}
	p.set(func(p *fakeProbe) { p.viaErr = errors.New("not in table") })
	if err := c.Healthy(); err == nil {
		t.Fatal("no default route reads healthy")
	}
}

func TestCaptureStartRefusals(t *testing.T) {
	shorten(t, 200*time.Millisecond, time.Second)
	dir := t.TempDir()
	bin := helperBinary(t)
	cases := map[string]func() Capture{
		"relative binary": func() Capture { return testCapture(t, "sing-box", 4242, dir, basicProbe(), nil, nil) },
		"relative dir":    func() Capture { return testCapture(t, bin, 4242, "state", basicProbe(), nil, nil) },
		"gid zero":        func() Capture { return testCapture(t, bin, 0, dir, basicProbe(), nil, nil) },
		"gid too big":     func() Capture { return testCapture(t, bin, 70000, dir, basicProbe(), nil, nil) },
		"probe fails": func() Capture {
			return testCapture(t, bin, 4242, dir, &fakeProbe{ifErr: errors.New("ifconfig broke")}, nil, nil)
		},
		"no dir": func() Capture {
			return testCapture(t, bin, 4242, filepath.Join(dir, "missing"), basicProbe(), nil, nil)
		},
		"start fails": func() Capture {
			return testCapture(t, bin, 4242, dir, basicProbe(), func(*exec.Cmd) error { return errors.New("no exec") }, nil)
		},
		"start lies": func() Capture {
			return testCapture(t, bin, 4242, dir, basicProbe(), func(*exec.Cmd) error { return nil }, nil)
		},
		"real start, missing binary": func() Capture {
			return testCapture(t, filepath.Join(dir, "absent"), 4242, dir, basicProbe(), nil, nil)
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			c := mk()
			if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil {
				t.Fatal("accepted")
			}
			noFile(t, dir)
			if err := c.Stop(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCaptureWriteFailsCleansUp(t *testing.T) {
	dir := t.TempDir()
	old := syncFile
	syncFile = func(*os.File) error { return errors.New("disk gone") }
	t.Cleanup(func() { syncFile = old })
	c := testCapture(t, helperBinary(t), 4242, dir, basicProbe(), nil, nil)
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil || !strings.Contains(err.Error(), "disk gone") {
		t.Fatalf("err %v", err)
	}
	noFile(t, dir)
}

func TestCaptureVerifyRefusedNeverStarts(t *testing.T) {
	dir := t.TempDir()
	started := false
	pinDarwin(t)
	c := newCapture(helperBinary(t), strings.Repeat("ab", 32), 0, 4242, dir, basicProbe(), func(*exec.Cmd) error {
		started = true
		return nil
	}, nil)
	var gotPath, gotDigest string
	c.verify = func(p, d string) error {
		gotPath, gotDigest = p, d
		return errors.New("digest differs")
	}
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil || !strings.Contains(err.Error(), "digest differs") {
		t.Fatalf("err %v", err)
	}
	if started {
		t.Fatal("a core that failed verification was started")
	}
	if gotPath != helperBinary(t) || gotDigest != strings.Repeat("ab", 32) {
		t.Fatalf("verified %q %q", gotPath, gotDigest)
	}
	noFile(t, dir)
}

// panicProbe panics on the readiness read, once the child is running.
type panicProbe struct{ *fakeProbe }

func (panicProbe) DefaultVia() (string, error) { panic("probe blew up") }

func TestCapturePanicInReadinessKills(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, panicProbe{p}, startAs("ignore-term", p, nil), group)
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("no panic")
			}
		}()
		_, _ = c.Start([]byte(`{"cfg":1}`))
	}()
	select {
	case err := <-c.Exited():
		if err == nil {
			t.Fatal("a killed child reported a clean exit")
		}
	default:
		t.Fatal("a panic in readiness left the child running")
	}
	noFile(t, dir)
}

func TestCaptureStopSweepsTheGroup(t *testing.T) {
	// The core goes on SIGTERM; what it spawned ignores SIGTERM and would
	// outlive it without the sweep.
	shorten(t, 5*time.Second, 3*time.Second)
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("spawn", p, moveTo("utun7")), group)
	if _, err := c.Start([]byte(`{"cfg":1}`)); err != nil {
		t.Fatal(err)
	}
	waitLog(t, c)
	var pid int
	for _, l := range strings.Split(c.Log(), "\n") {
		if _, err := fmt.Sscanf(l, "grandchild %d", &pid); err == nil {
			break
		}
	}
	if pid == 0 {
		t.Fatalf("no grandchild in %q", c.Log())
	}
	// Give the grandchild time to install its SIGTERM handler.
	time.Sleep(100 * time.Millisecond)
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the grandchild outlived Stop")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// grandchildOf reads the pid the spawning helper printed.
func grandchildOf(t *testing.T, c Capture) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, l := range strings.Split(c.Log(), "\n") {
			var pid int
			if _, err := fmt.Sscanf(l, "grandchild %d", &pid); err == nil {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no grandchild in %q", c.Log())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A core that exits by itself leaves its group behind as surely as one that is
// stopped: what it spawned is swept right after the reap, while the group id
// is still reserved by the members it has left.
func TestCaptureOwnExitSweepsTheGroup(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the group sweep is darwin's")
	}
	shorten(t, 5*time.Second, 3*time.Second)
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("spawn-exit", p, moveTo("utun7")), group)
	if _, err := c.Start([]byte(`{"cfg":1}`)); err != nil {
		t.Fatal(err)
	}
	pid := grandchildOf(t, c)
	waitExited(t, c)
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the grandchild outlived its core's own exit")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Exited is sent only once the core's output has reached the log, so the
// tail a blocked error carries holds the core's last words; so does Log()
// when Start fails.
func TestCaptureExitedAfterTheLastLines(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	slowCopy(t, 150*time.Millisecond)
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("spawn-exit", p, moveTo("utun7")), group)
	if _, err := c.Start([]byte(`{"cfg":1}`)); err != nil {
		t.Fatal(err)
	}
	pid := grandchildOf(t, c)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	waitExited(t, c)
	if !strings.Contains(c.Log(), "last words") {
		t.Fatalf("Exited came before the last lines: %q", c.Log())
	}

	c = testCapture(t, helperBinary(t), 4242, dir, p, startAs("exit3", p, nil), group)
	p.set(func(p *fakeProbe) { p.ifaces, p.via = []string{"lo0", "en0"}, "en0" })
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil {
		t.Fatal("ready with no process")
	}
	if !strings.Contains(c.Log(), "stderr line") {
		t.Fatalf("Start failed before the log was complete: %q", c.Log())
	}
}

// A copier that never finishes — something the core spawned holds the output
// open and is not swept — holds Exited back by logDrain at most.
func TestCaptureExitedDoesNotWaitForeverOnTheLog(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	old := logDrain
	logDrain = 50 * time.Millisecond
	t.Cleanup(func() { logDrain = old })
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	oldCopy := copyLog
	copyLog = func(dst io.Writer, src io.Reader) (int64, error) {
		<-block
		return oldCopy(dst, src)
	}
	t.Cleanup(func() { copyLog = oldCopy })
	dir := t.TempDir()
	p := basicProbe()
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("exit3", p, nil), group)
	start := time.Now()
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil {
		t.Fatal("ready with no process")
	}
	waitExited(t, c)
	if time.Since(start) > 3*time.Second {
		t.Fatal("Exited waited past logDrain")
	}
}

// slowCopy makes the core's output reach the log late, the way a busy
// broker's copier does.
func slowCopy(t *testing.T, d time.Duration) {
	t.Helper()
	old := copyLog
	copyLog = func(dst io.Writer, src io.Reader) (int64, error) {
		return old(slowWriter{dst, d}, src)
	}
	t.Cleanup(func() { copyLog = old })
}

// slowWriter holds each write back by d before it reaches w.
type slowWriter struct {
	w io.Writer
	d time.Duration
}

func (s slowWriter) Write(p []byte) (int, error) {
	time.Sleep(s.d)
	return s.w.Write(p)
}

func TestRingKeepsTheTail(t *testing.T) {
	r := &ring{max: 16}
	if r.String() != "" {
		t.Fatal("empty ring not empty")
	}
	n, err := r.Write([]byte("first line\nsecond\x07 line\nthird"))
	if err != nil || n != 29 {
		t.Fatal(n, err)
	}
	// The cap cut "second" mid-line, so that partial line is dropped.
	if got := r.String(); got != "third" {
		t.Fatalf("%q", got)
	}
	r = &ring{max: 64}
	_, _ = r.Write([]byte("a\tb\n\nc\x1b[2Jd\n"))
	if got := r.String(); got != "a b\ncd" {
		t.Fatalf("%q", got)
	}
	r = &ring{max: 4}
	_, _ = r.Write([]byte("abcdefgh"))
	if got := r.String(); got != "" {
		t.Fatalf("a single overlong line is a partial line: %q", got)
	}
}

func TestParseDefaultVia(t *testing.T) {
	out := "   route to: default\ndestination: default\n  interface: utun4\n      flags: <UP>\n"
	if got, err := parseRouteInterface(out); err != nil || got != "utun4" {
		t.Fatal(got, err)
	}
	if _, err := parseRouteInterface("destination: default\n"); err == nil {
		t.Fatal("no interface line accepted")
	}
}

type runCall struct {
	stdout, stderr string
	err            error
}

func probeRun(c runCall, seen *[]string) Runner {
	return func(_ context.Context, _ string, args ...string) (string, string, error) {
		*seen = append(*seen, strings.Join(args, " "))
		return c.stdout, c.stderr, c.err
	}
}

func TestRouteProbe(t *testing.T) {
	var seen []string
	p := routeProbe{
		route:    probeRun(runCall{stdout: routeAnswer("default", "default", "utun2")}, &seen),
		ifconfig: probeRun(runCall{stdout: "lo0 en0 utun2\n"}, &seen),
	}
	if via, err := p.DefaultVia(); err != nil || via != "utun2" {
		t.Fatal(via, err)
	}
	if l, err := p.Interfaces(); err != nil || strings.Join(l, ",") != "lo0,en0,utun2" {
		t.Fatal(l, err)
	}
	if !p.Exists("utun2") || p.Exists("utun9") {
		t.Fatal("Exists")
	}
	if strings.Join(seen, "|") != "-n get 8.8.8.8|-n get 208.67.222.222|-l|-l|-l" {
		t.Fatalf("calls %q", seen)
	}
	bad := routeProbe{
		route:    probeRun(runCall{stderr: "not in table", err: errors.New("exit 1")}, &seen),
		ifconfig: probeRun(runCall{err: errors.New("exit 1")}, &seen),
	}
	if _, err := bad.DefaultVia(); err == nil || !strings.Contains(err.Error(), "not in table") {
		t.Fatal(err)
	}
	if _, err := bad.Interfaces(); err == nil {
		t.Fatal("ifconfig failure accepted")
	}
	if bad.Exists("lo0") {
		t.Fatal("an unreadable list reads as present")
	}
}

// splitRoute is `route -n get` as macOS answers it while sing-box's auto_route
// is up (measured on macOS 27 with sing-box 1.13.13): the system default route
// stays on the physical adapter, and the capture's utun carries the two halves
// of the address space as split routes (1, 2/7, 4/6, 8/5, ... and 128/1). Asking
// for "default" therefore never names the utun.
func splitRoute(utun, physical string, seen *[]string) Runner {
	return func(_ context.Context, _ string, args ...string) (string, string, error) {
		*seen = append(*seen, strings.Join(args, " "))
		if args[len(args)-1] == "default" {
			return routeAnswer("default", "default", physical), "", nil
		}
		return routeAnswer("128.0.0.0", "128.0.0.0", utun), "", nil
	}
}

// The readiness and health probes must see the capture on a real machine,
// where the default route never moves (the first root run, Task 13: "the
// default route did not move to a new utun within 10s", with the core up and
// the split routes installed).
func TestRouteProbeSeesSplitDefaultRoutes(t *testing.T) {
	var seen []string
	p := routeProbe{route: splitRoute("utun6", "en0", &seen)}
	via, err := p.DefaultVia()
	if err != nil || via != "utun6" {
		t.Fatalf("DefaultVia = %q, %v; the halves of the address space go through utun6", via, err)
	}
}

// Halves that disagree are not a capture: one of them leaves on the physical
// adapter. The probe says so, naming both, and a teardown that is half done
// still reads as going through the utun.
func TestRouteProbeHalvesDisagree(t *testing.T) {
	calls := 0
	p := routeProbe{route: func(_ context.Context, _ string, _ ...string) (string, string, error) {
		calls++
		if calls == 1 {
			return routeAnswer("8.0.0.0", "248.0.0.0", "utun6"), "", nil
		}
		return routeAnswer("default", "default", "en0"), "", nil
	}}
	_, err := p.DefaultVia()
	var split *routeSplit
	if !errors.As(err, &split) || split.A != "utun6" || split.B != "en0" {
		t.Fatalf("err = %v, want a routeSplit naming utun6 and en0", err)
	}
	if !split.uses("utun6") || !split.uses("en0") || split.uses("utun7") {
		t.Fatal("uses")
	}
	if !strings.Contains(err.Error(), "utun6") || !strings.Contains(err.Error(), "en0") {
		t.Fatal(err)
	}
}

func TestRouteProbeSecondHalfUnreadable(t *testing.T) {
	calls := 0
	p := routeProbe{route: func(_ context.Context, _ string, _ ...string) (string, string, error) {
		calls++
		if calls == 1 {
			return routeAnswer("8.0.0.0", "248.0.0.0", "utun6"), "", nil
		}
		return "", "not in table", errors.New("exit 1")
	}}
	if _, err := p.DefaultVia(); err == nil || !strings.Contains(err.Error(), "not in table") {
		t.Fatal(err)
	}
}

func TestRouteProbeNoInterfaceLine(t *testing.T) {
	p := routeProbe{route: func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "destination: 8.8.8.8\n", "", nil
	}}
	if _, err := p.DefaultVia(); err == nil {
		t.Fatal("an answer with no interface line was accepted")
	}
}

func TestDNSFlusherRunsBothAndReportsBoth(t *testing.T) {
	var seen []string
	run := func(name string, err error) Runner {
		return func(_ context.Context, _ string, args ...string) (string, string, error) {
			seen = append(seen, name+" "+strings.Join(args, " "))
			return "", "stderr of " + name, err
		}
	}
	if err := dnsFlusher(run("dscacheutil", nil), run("killall", nil))(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(seen, "|") != "dscacheutil -flushcache|killall -HUP mDNSResponder" {
		t.Fatalf("calls %q", seen)
	}
	// One failing does not stop the other, and both are reported.
	seen = nil
	err := dnsFlusher(run("dscacheutil", errors.New("a")), run("killall", errors.New("b")))()
	if err == nil || len(seen) != 2 || !strings.Contains(err.Error(), "dscacheutil -flushcache: a") ||
		!strings.Contains(err.Error(), "killall -HUP mDNSResponder: b") {
		t.Fatalf("err %v, calls %q", err, seen)
	}
}

// A tunnel that is not ours comes up in the readiness window: a VPN client
// brings a new utun with the same split routes. It must not be taken for the
// capture. Only the capture's utun carries 172.19.0.1 (Task 8's concern, closed
// here): the foreign one is never ready, and the capture's own is, even when it
// arrives after the foreign one.
func TestCaptureReadinessIgnoresAForeignUtunWithSplitRoutes(t *testing.T) {
	shorten(t, 400*time.Millisecond, time.Second)
	dir := t.TempDir()
	p := basicProbe()
	p.foreign = map[string]bool{"utun9": true}
	c := testCapture(t, helperBinary(t), 4242, dir, p, startAs("sleep", p, moveTo("utun9")), group)
	if _, err := c.Start([]byte(`{"cfg":1}`)); err == nil {
		t.Fatal("a foreign utun carrying the split routes was taken for the capture")
	}
	waitExited(t, c)

	// The foreign tunnel is up first, and ours follows within the window.
	shorten(t, 5*time.Second, time.Second)
	p = basicProbe()
	p.foreign = map[string]bool{"utun9": true}
	c = testCapture(t, helperBinary(t), 4242, dir, p, startAs("sleep", p, func(p *fakeProbe) {
		moveTo("utun9")(p)
		go func() {
			time.Sleep(100 * time.Millisecond)
			p.set(moveTo("utun8"))
		}()
	}), group)
	iface, err := c.Start([]byte(`{"cfg":1}`))
	if err != nil {
		t.Fatalf("%v; log %q", err, c.Log())
	}
	if iface != "utun8" {
		t.Fatalf("the capture's utun is utun8, got %s", iface)
	}
	_ = c.Stop()
}

const ifconfigUTUN = "utun6: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> mtu 9000\n" +
	"\tinet 172.19.0.1 --> 172.19.0.1 netmask 0xfffffffc\n" +
	"\tinet6 fe80::68d9:13bc:f0f2:39df%utun6 prefixlen 64 scopeid 0x19\n" +
	"\tinet6 fdfe:dcba:9876::1 prefixlen 126 secured\n"

// ifconfigFor is a utun as another tunnel client could present it, with one
// property of the capture's changed.
func ifconfigFor(mtu, v4, v6 string) string {
	out := "utun6: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> mtu " + mtu + "\n"
	if v4 != "" {
		out += "\tinet " + v4 + " --> " + v4 + " netmask 0xfffffffc\n"
	}
	out += "\tinet6 fe80::68d9:13bc:f0f2:39df%utun6 prefixlen 64 scopeid 0x19\n"
	if v6 != "" {
		out += "\tinet6 " + v6 + " prefixlen 126 secured\n"
	}
	return out
}

// The capture is a utun with all three: 172.19.0.1, MTU 9000, and (when IPv6 is
// proxied) fdfe:dcba:9876::1. A foreign tunnel that borrows 172.19.0.1, which
// sing-box-based clients use, is told apart by the other two (review N4).
func TestRouteProbeIsCaptureNeedsAllThree(t *testing.T) {
	var seen []string
	check := func(out string, wantV6 bool) bool {
		return routeProbe{ifconfig: probeRun(runCall{stdout: out}, &seen)}.IsCapture("utun6", wantV6)
	}
	if !check(ifconfigUTUN, true) || !check(ifconfigUTUN, false) {
		t.Fatal("the capture's own ifconfig output was not recognised")
	}
	for name, tc := range map[string]struct {
		out    string
		wantV6 bool
	}{
		"wrong v4":      {ifconfigFor("9000", "172.19.0.5", "fdfe:dcba:9876::1"), false},
		"no v4":         {ifconfigFor("9000", "", "fdfe:dcba:9876::1"), false},
		"wrong mtu":     {ifconfigFor("1500", "172.19.0.1", "fdfe:dcba:9876::1"), false},
		"wrong v6":      {ifconfigFor("9000", "172.19.0.1", "fd00:1::1"), true},
		"no v6":         {ifconfigFor("9000", "172.19.0.1", ""), true},
		"v6 is only ll": {ifconfigFor("9000", "172.19.0.1", "fe80::1"), true},
	} {
		if check(tc.out, tc.wantV6) {
			t.Errorf("%s: a foreign utun was taken for the capture", name)
		}
	}
	// With IPv6 blocked the capture has no v6 address, and one is not demanded.
	if !check(ifconfigFor("9000", "172.19.0.1", ""), false) {
		t.Error("a v4-only capture was refused with IPv6 blocked")
	}
	if check("utun6: mtu\n\tinet 172.19.0.1 --> x\n", false) || check("", false) {
		t.Error("an unparsable ifconfig read as the capture")
	}
	if (routeProbe{ifconfig: probeRun(runCall{stdout: ifconfigUTUN}, &seen)}).IsCapture("en0; rm", false) {
		t.Fatal("a name that is not a utun reached ifconfig")
	}
	bad := routeProbe{ifconfig: probeRun(runCall{err: errors.New("exit 1")}, &seen)}
	if bad.IsCapture("utun6", false) {
		t.Fatal("an unreadable interface reads as the capture")
	}
}

// Readiness asks for the v6 address exactly when the config gives the capture
// one: the v4-only capture of ipv6=block must not be refused for lacking it.
func TestCaptureReadinessWantsV6OnlyWhenTheConfigHasIt(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	for cfg, want := range map[string]bool{
		`{"address":["172.19.0.1/30","fdfe:dcba:9876::1/126"]}`: true,
		`{"address":["172.19.0.1/30"]}`:                         false,
	} {
		p := basicProbe()
		c := testCapture(t, helperBinary(t), 4242, t.TempDir(), p, startAs("sleep", p, moveTo("utun7")), group)
		if _, err := c.Start([]byte(cfg)); err != nil {
			t.Fatal(err)
		}
		p.mu.Lock()
		got := p.askedV6
		p.mu.Unlock()
		if len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("config %s: readiness asked wantV6=%v, want %v", cfg, got, want)
		}
		_ = c.Stop()
	}
}

// routeAnswer is `route -n get` as macOS prints it: a host route has no mask
// line, the default route says "default" for both.
func routeAnswer(dest, mask, iface string) string {
	s := "   route to: x\ndestination: " + dest + "\n"
	if mask != "" {
		s += "       mask: " + mask + "\n"
	}
	return s + "  interface: " + iface + "\n      flags: <UP,DONE>\n"
}

func routeTable(t *testing.T, answers map[string]string, seen *[]string) Runner {
	return func(_ context.Context, _ string, args ...string) (string, string, error) {
		addr := args[len(args)-1]
		*seen = append(*seen, addr)
		a, ok := answers[addr]
		if !ok {
			t.Fatalf("route -n get %s was not expected", addr)
		}
		return a, "", nil
	}
}

// Happ (and VPN clients like it) install static host routes past their own
// tunnel, 8.8.8.8 among them (measured 2026-11-18: `8.8.8.8 172.100.0.1 UGHS
// en0`), and macOS clones a host route for any address in use. Such a route
// answers for one address, not for the half of the address space the probe
// stands for, so the probe moves on to another address in the same half: the
// capture still holds the machine, and a packet to the excepted host meets the
// anchor's block.
func TestRouteProbeSkipsARouteNarrowerThanTheCapture(t *testing.T) {
	var seen []string
	p := routeProbe{route: routeTable(t, map[string]string{
		"8.8.8.8":        routeAnswer("8.8.8.8", "", "en0"),
		"51.0.0.1":       routeAnswer("32.0.0.0", "224.0.0.0", "utun7"),
		"208.67.222.222": routeAnswer("128.0.0.0", "128.0.0.0", "utun7"),
	}, &seen)}
	via, err := p.DefaultVia()
	if err != nil || via != "utun7" {
		t.Fatalf("DefaultVia = %q, %v; both halves go through utun7, only 8.8.8.8 is excepted", via, err)
	}
	if strings.Join(seen, "|") != "8.8.8.8|51.0.0.1|208.67.222.222" {
		t.Fatalf("asked %q", seen)
	}
}

// A network route narrower than the capture's narrowest piece (/8) is an
// exception too: Happ's 100.64/10 and 172.16/12 are of this kind.
func TestRouteProbeSkipsANarrowNetworkRoute(t *testing.T) {
	var seen []string
	p := routeProbe{route: routeTable(t, map[string]string{
		"8.8.8.8":        routeAnswer("8.0.0.0", "248.0.0.0", "utun7"),
		"208.67.222.222": routeAnswer("208.64.0.0", "255.240.0.0", "en0"),
		"139.0.0.1":      routeAnswer("128.0.0.0", "128.0.0.0", "utun7"),
	}, &seen)}
	if via, err := p.DefaultVia(); err != nil || via != "utun7" {
		t.Fatalf("DefaultVia = %q, %v", via, err)
	}
}

// The physical default route and the capture's /8 piece both count.
func TestRouteProbeCountsTheDefaultAndASlash8(t *testing.T) {
	var seen []string
	p := routeProbe{route: routeTable(t, map[string]string{
		"8.8.8.8":        routeAnswer("default", "default", "en0"),
		"208.67.222.222": routeAnswer("default", "default", "en0"),
	}, &seen)}
	if via, err := p.DefaultVia(); err != nil || via != "en0" {
		t.Fatalf("DefaultVia = %q, %v", via, err)
	}
	seen = nil
	p = routeProbe{route: routeTable(t, map[string]string{
		"8.8.8.8":        routeAnswer("8.0.0.0", "255.0.0.0", "utun7"),
		"208.67.222.222": routeAnswer("128.0.0.0", "128.0.0.0", "en0"),
	}, &seen)}
	var split *routeSplit
	if _, err := p.DefaultVia(); !errors.As(err, &split) || split.A != "utun7" || split.B != "en0" {
		t.Fatalf("err = %v, want the halves split between utun7 and en0", err)
	}
}

// A half whose every probe address is excepted says nothing about where that
// half goes, and the probe says so rather than guessing.
func TestRouteProbeHalfWithOnlyExceptions(t *testing.T) {
	var seen []string
	answers := map[string]string{"8.8.8.8": routeAnswer("default", "default", "utun7")}
	for _, a := range []string{"208.67.222.222", "139.0.0.1", "185.0.0.1"} {
		answers[a] = routeAnswer(a, "", "en0")
	}
	p := routeProbe{route: routeTable(t, answers, &seen)}
	_, err := p.DefaultVia()
	if err == nil || !strings.Contains(err.Error(), "narrower") {
		t.Fatalf("err = %v, want one that says every address of the half had a narrower route", err)
	}
}

func TestRoutePrefix(t *testing.T) {
	for _, c := range []struct {
		out  string
		want int
	}{
		{routeAnswer("default", "default", "en0"), 0},
		{routeAnswer("128.0.0.0", "128.0.0.0", "utun7"), 1},
		{routeAnswer("1.0.0.0", "255.0.0.0", "utun7"), 8},
		{routeAnswer("100.64.0.0", "255.192.0.0", "en0"), 10},
		{routeAnswer("8.8.8.8", "", "en0"), 32},
	} {
		got, err := parseRoutePrefix(c.out)
		if err != nil || got != c.want {
			t.Errorf("%q: %d, %v; want %d", c.out, got, err, c.want)
		}
	}
	for _, bad := range []string{"  interface: en0\n", routeAnswer("10.0.0.0", "255.0.255.0", "en0"), routeAnswer("10.0.0.0", "nonsense", "en0")} {
		if _, err := parseRoutePrefix(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A fallback address the route command cannot answer is the probe's error, as
// the first address's is.
func TestRouteProbeFallbackUnreadable(t *testing.T) {
	calls := 0
	p := routeProbe{route: func(_ context.Context, _ string, _ ...string) (string, string, error) {
		calls++
		if calls == 1 {
			return routeAnswer("8.8.8.8", "", "en0"), "", nil
		}
		return "", "not in table", errors.New("exit 1")
	}}
	if _, err := p.DefaultVia(); err == nil || !strings.Contains(err.Error(), "51.0.0.1") {
		t.Fatal(err)
	}
	p = routeProbe{route: func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "  interface: en0\n", "", nil
	}}
	if _, err := p.DefaultVia(); err == nil || !strings.Contains(err.Error(), "no destination") {
		t.Fatal(err)
	}
}

func TestCaptureIfaceNameLinux(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)

	pre := &fakeProbe{ifaces: []string{"lo", "eth0", "noctis0"}, via: "eth0"}
	called := false
	c := testCapture(t, helperBinary(t), 4242, t.TempDir(), pre, func(*exec.Cmd) error { called = true; return nil }, group)
	// After the helper, which pins the darwin predicate.
	captureIfaceName = func(n string) bool { return n == CaptureIface }
	if _, err := c.Start([]byte(`{}`)); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v", err)
	}
	if called {
		t.Fatal("the starter ran")
	}

	p := &fakeProbe{ifaces: []string{"lo", "eth0"}, via: "eth0"}
	c = testCapture(t, helperBinary(t), 4242, t.TempDir(), p, startAs("sleep", p, moveTo("noctis0")), group)
	captureIfaceName = func(n string) bool { return n == CaptureIface }
	iface, err := c.Start([]byte(`{}`))
	if err != nil {
		t.Fatalf("%v; log %q", err, c.Log())
	}
	t.Cleanup(func() { c.Stop() })
	if iface != "noctis0" {
		t.Fatalf("iface %q", iface)
	}
}

func TestCaptureHandsItsDirToTheCoreUser(t *testing.T) {
	shorten(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	p := basicProbe()
	var seen []string
	ran := false
	c := testCapture(t, helperBinary(t), 4242, dir, p, func(cmd *exec.Cmd) error {
		ran = true
		return startAs("sleep", p, moveTo("utun7"))(cmd)
	}, group)
	c.own = func(path string) error {
		if ran {
			t.Error("own after the starter")
		}
		seen = append(seen, path)
		return nil
	}
	if _, err := c.Start([]byte(`{}`)); err != nil {
		t.Fatalf("%v; log %q", err, c.Log())
	}
	t.Cleanup(func() { c.Stop() })
	if len(seen) != 2 || seen[0] != dir || seen[1] != cfgFile(dir) {
		t.Fatalf("own saw %v", seen)
	}

	dir = t.TempDir()
	c = testCapture(t, helperBinary(t), 4242, dir, basicProbe(), func(*exec.Cmd) error { t.Error("starter ran"); return nil }, group)
	c.own = func(path string) error {
		if path == dir {
			return nil
		}
		return errors.New("no chown")
	}
	if _, err := c.Start([]byte(`{}`)); err == nil || !strings.Contains(err.Error(), "handing the capture directory") {
		t.Fatalf("err = %v", err)
	}
	noFile(t, dir)
}
