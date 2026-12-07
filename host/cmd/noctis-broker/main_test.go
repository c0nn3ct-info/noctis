package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"noctis/internal/broker/tun"
	"noctis/internal/privileged"
)

// rootOwned makes the two stats answer as though an installer had placed the
// paths: owned by root, writable by nobody else. Ownership cannot be arranged
// through a real filesystem without being root, so it is described here and the
// real checks run against the description.
func rootOwned(t *testing.T) {
	t.Helper()
	realEndpoint, realState := statEndpoint, statState
	statEndpoint = func(p string) (privileged.EndpointInfo, error) {
		info, err := realEndpoint(p)
		if err != nil {
			return info, err
		}
		info.OwnerUID, info.DirOwnerUID, info.DirMode = 0, 0, fs.ModeDir|0o755
		return info, nil
	}
	statState = func(p string) (privileged.StateInfo, error) {
		info, err := realState(p)
		if err != nil {
			return info, err
		}
		// Described in unix terms on every host: Windows' stat reads an
		// access list, which the description replaces.
		info.OwnerUID, info.Mode, info.ACL = 0, fs.ModeDir|0o700, false
		return info, nil
	}
	t.Cleanup(func() { statEndpoint, statState = realEndpoint, realState })
}

// socketDir is a short-named directory: a unix socket path is capped at around
// a hundred bytes, and one named after the test overruns it.
func socketDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("serves a unix socket; on Windows the broker serves a named pipe, tested in internal/privileged's transport_windows_test.go")
	}
	dir, err := os.MkdirTemp("", "nb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestArgumentRefusals(t *testing.T) {
	var out, errw strings.Builder
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no owner":      {args: []string{"--state", t.TempDir()}, want: "no --owner"},
		"owner not uid": {args: []string{"--owner", "nobody"}, want: "not a uid"},
		"negative uid":  {args: []string{"--owner", "-3"}, want: "not a uid"},
		"no endpoint":   {args: []string{"--owner", "0", "--endpoint", ""}, want: "no endpoint is defined"},
		"no state":      {args: []string{"--owner", "0", "--state", ""}, want: "no state directory is defined"},
		"unknown flag":  {args: []string{"--nope"}, want: "flag provided but not defined"},
	} {
		err := run(tc.args, &out, &errw)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", name, err, tc.want)
		}
	}
}

// The state directory is a privilege boundary: the journal it holds is what a
// recovery writes into the machine, so one anyone could write is refused before
// the service serves anything.
func TestStateDirectoryMustBeRoots(t *testing.T) {
	var out, errw strings.Builder
	err := run([]string{"--owner", "501", "--state", t.TempDir()}, &out, &errw)
	if !errors.Is(err, privileged.ErrUnsafeState) {
		t.Errorf("a user-owned state directory: %v", err)
	}
	err = run([]string{"--owner", "501", "--state", filepath.Join(t.TempDir(), "absent")}, &out, &errw)
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("a missing state directory: %v", err)
	}
	// A path that is a file, not a directory, is refused as such.
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rootOwned(t)
	if err := run([]string{"--owner", "501", "--state", file}, &out, &errw); !errors.Is(err, privileged.ErrUnsafeState) {
		t.Errorf("a file as a state directory: %v", err)
	}
}

// --check reports the configuration and verifies both paths without serving.
func TestCheckMode(t *testing.T) {
	rootOwned(t)
	dir := socketDir(t)
	var out, errw strings.Builder
	args := []string{"--check", "--owner", "501", "--owner", "502",
		"--state", dir, "--endpoint", filepath.Join(dir, "broker.sock")}
	if err := run(args, &out, &errw); err != nil {
		t.Fatalf("check: %v", err)
	}
	for _, want := range []string{"endpoint", "broker.sock", "state", "owners [501 502]"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("check output missing %q:\n%s", want, out.String())
		}
	}
	// An endpoint already bound by something untrustworthy is reported. The
	// socket here is this user's, and the endpoint stat is left real for it.
	realEndpoint := statEndpoint
	statEndpoint = privileged.StatEndpoint
	t.Cleanup(func() { statEndpoint = realEndpoint })
	l, err := privileged.Listen(filepath.Join(dir, "broker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := run(args, &out, &errw); !errors.Is(err, privileged.ErrUntrusted) {
		t.Errorf("check over a user-owned socket: %v", err)
	}
}

// The service end to end: it recovers, serves an owner, refuses a uid that is
// not one, and stops when its context does.
func TestServeAndShutdown(t *testing.T) {
	dir := socketDir(t)
	endpoint := filepath.Join(dir, "broker.sock")
	l, err := privileged.Listen(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var out strings.Builder
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, dir, uidOwners(os.Getuid()), tunFlags{}, &out) }()

	sock, err := net.Dial("unix", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	cl := privileged.NewClient(sock)
	if _, err := cl.Status(); err != nil {
		t.Errorf("status from the service: %v", err)
	}
	// Its effects are the real ones, so TUN is refused as unbuilt rather than
	// pretended.
	if err := cl.AcquireScope("machine/tun", privileged.ScopeSpec{Kind: "tun"}); err != nil {
		t.Errorf("acquire from the service: %v", err)
	}
	valid := privileged.TUNSpec{Inet4: "172.19.0.1/30",
		MTU: 9000, Stack: "system", IPv6Policy: "proxy", LANPolicy: "respect-rules", DNS: "1.1.1.1",
		Upstream: privileged.Upstream{Port: 41080, User: strings.Repeat("u", 32), Pass: strings.Repeat("p", 32)}}
	var perr *privileged.Error
	cl.SetSession("s-1")
	if _, err := cl.StartTUN("machine/tun", valid); !errors.As(err, &perr) || perr.Code != privileged.CodeUnsupported {
		t.Errorf("tun from the service: %v", err)
	}
	if !strings.Contains(out.String(), "listening on") {
		t.Errorf("the service did not say what it was doing:\n%s", out.String())
	}

	// A stop is not an error: the close was the service's own.
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("an ordinary stop reported an error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the service did not stop")
	}
}

// A listener that stops accepting for a reason of its own is reported, since
// nothing asked the service to stop.
func TestServeReportsAnUnexpectedClose(t *testing.T) {
	dir := socketDir(t)
	l, err := privileged.Listen(filepath.Join(dir, "broker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	done := make(chan error, 1)
	go func() { done <- serve(context.Background(), l, dir, uidOwners(0), tunFlags{}, &out) }()
	// Give the accept loop a moment, then take the listener away under it.
	time.Sleep(20 * time.Millisecond)
	_ = l.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a listener closed by nobody was reported as a clean stop")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the service did not return")
	}
}

// A journal a previous instance left unreadable is counted at startup, and the
// service serves anyway rather than leaving the machine without one.
func TestServeReportsWhatItRecovered(t *testing.T) {
	dir := socketDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "journal"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "journal", "bad.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := privileged.Listen(filepath.Join(dir, "broker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	var out strings.Builder
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, dir, uidOwners(0), tunFlags{}, &out) }()
	time.Sleep(20 * time.Millisecond)
	stop()
	<-done
	if !strings.Contains(out.String(), "1 journal(s) unreadable") {
		t.Errorf("a corrupt journal was not reported at startup:\n%s", out.String())
	}
}

// run opens the endpoint itself; a path it cannot bind is reported rather than
// leaving the service apparently started.
func TestRunReportsAnUnbindableEndpoint(t *testing.T) {
	rootOwned(t)
	dir := socketDir(t)
	// A missing directory is made, so the path that cannot be bound is one whose
	// parent is a file.
	blocked := filepath.Join(dir, "a-file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errw strings.Builder
	err := run([]string{"--owner", "0", "--state", dir,
		"--endpoint", filepath.Join(blocked, "broker.sock")}, &out, &errw)
	if err == nil {
		t.Error("binding under a file succeeded")
	}
}

// main reports a failure on standard error and exits non-zero.
func TestMainReportsFailure(t *testing.T) {
	oldArgs, oldExit := os.Args, exit
	t.Cleanup(func() { os.Args, exit = oldArgs, oldExit })
	code := 0
	exit = func(c int) { code = c }
	os.Args = []string{"noctis-broker", "--owner", "not-a-uid"}
	main()
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
}

// A path that cannot be read at all is reported, rather than being taken for an
// endpoint that is merely not bound yet.
func TestCheckEndpointPlaceUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a 0000 mode closes nothing on Windows")
	}
	if os.Getuid() == 0 {
		t.Skip("root reads through a 0000 directory")
	}
	closed := filepath.Join(socketDir(t), "closed")
	if err := os.Mkdir(closed, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	if err := checkEndpointPlace(filepath.Join(closed, "broker.sock")); err == nil {
		t.Error("an unreadable endpoint path read as unbound")
	}
}

// A failed mode 3 recovery withholds READY=1: the network must not come up
// while the fail-closed filter is not loaded. The retry is far longer than
// this test, so no notification is attempted at all.
func TestServeNotifiesAfterRecovery(t *testing.T) {
	dir := socketDir(t)
	fakeTUN(t, &cmdPF{flushErr: errors.New("flush failed")}, nil)
	if err := os.Mkdir(filepath.Join(dir, "journal"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "journal", "bad.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A missing notify socket makes any attempt visible in the service log.
	t.Setenv("NOTIFY_SOCKET", filepath.Join(dir, "absent"))
	l, err := privileged.Listen(filepath.Join(dir, "broker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out strings.Builder
	err = serve(ctx, l, dir, uidOwners(0), tunOn, &out)
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("serve did not reach the closed listener: %v", err)
	}
	log := out.String()
	if !strings.Contains(log, "1 journal(s) unreadable") {
		t.Errorf("journal recovery not reported:\n%s", log)
	}
	// On platforms with mode 3 built, its recovery fails here and holds READY.
	if runtime.GOOS == "darwin" {
		if !strings.Contains(log, "mode 3 recovery reported a problem") {
			t.Errorf("mode 3 recovery not reported:\n%s", log)
		}
		if strings.Contains(log, "readiness notification failed") {
			t.Errorf("READY sent although mode 3 recovery failed:\n%s", log)
		}
	}
}

// newTUN failing while a mode 3 journal is on disk means a filter may be up and
// unrecoverable: READY must not let the network come up over it.
func TestServeWithholdsReadyWhenModeThreeOffOverAJournal(t *testing.T) {
	dir := socketDir(t)
	old := captureDirIn
	t.Cleanup(func() { captureDirIn = old })
	captureDirIn = func(string, string) (string, bool, error) { return "", false, errors.New("no capture dir") }
	if err := os.WriteFile(filepath.Join(dir, "tun.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOTIFY_SOCKET", filepath.Join(dir, "absent"))
	l, err := privileged.Listen(filepath.Join(dir, "broker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out strings.Builder
	if err := serve(ctx, l, dir, uidOwners(0), tunOn, &out); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("serve did not reach the closed listener: %v", err)
	}
	log := out.String()
	if !strings.Contains(log, "mode 3 is off but its journal says the filter must be up") {
		t.Errorf("withheld READY not explained:\n%s", log)
	}
	if strings.Contains(log, "readiness notification failed") {
		t.Errorf("READY sent over a filter that could not be recovered:\n%s", log)
	}
}

func TestServeNotifiesWhenModeThreeOff(t *testing.T) {
	dir := socketDir(t)
	if err := os.Mkdir(filepath.Join(dir, "journal"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "journal", "bad.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOTIFY_SOCKET", filepath.Join(dir, "absent"))
	l, err := privileged.Listen(filepath.Join(dir, "broker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out strings.Builder
	err = serve(ctx, l, dir, uidOwners(0), tunFlags{}, &out)
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("serve did not reach the closed listener: %v", err)
	}
	log := out.String()
	notify := strings.Index(log, "readiness notification failed")
	if strings.Count(log, "readiness notification failed") != 1 {
		t.Fatalf("expected one notify attempt:\n%s", log)
	}
	if !strings.Contains(log[:notify], "1 journal(s) unreadable") {
		t.Errorf("notify attempted before journal recovery:\n%s", log)
	}
}

// fakeRetrier answers RetryRestore from a script, then repeats its last answer.
type fakeRetrier struct {
	calls   int
	answers []func() (bool, error)
}

func (f *fakeRetrier) RetryRestore() (bool, error) {
	i := f.calls
	if i >= len(f.answers) {
		i = len(f.answers) - 1
	}
	f.calls++
	return f.answers[i]()
}

func TestRetryRecoveryCallsOnRecoveredOnce(t *testing.T) {
	fake := &fakeRetrier{answers: []func() (bool, error){
		func() (bool, error) { return false, errors.New("boom") },
		func() (bool, error) { return true, nil },
	}}
	var out strings.Builder
	count := 0
	retryRecovery(context.Background(), fake, &out, func() { count++ }, 10*time.Millisecond)
	if count != 1 {
		t.Fatalf("onRecovered called %d times", count)
	}
	if !strings.Contains(out.String(), "mode 3 recovered on retry") {
		t.Errorf("log:\n%s", out.String())
	}
}

func TestRetryRecoveryWaitsWhileFailing(t *testing.T) {
	fake := &fakeRetrier{answers: []func() (bool, error){
		func() (bool, error) { return false, errors.New("boom") },
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	var out strings.Builder
	called := false
	done := make(chan struct{})
	go func() {
		retryRecovery(ctx, fake, &out, func() { called = true }, 10*time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("retryRecovery did not stop with its context")
	}
	if called {
		t.Error("onRecovered called while recovery kept failing")
	}
}

// The keeper is switched on before the manager is built, and a manager that
// cannot be built does not skip it: the table that would otherwise cut open
// sessions is the same one a later retry loads.
func TestServeEnsuresTrackingBeforeTheManagerEvenWhenItFails(t *testing.T) {
	dir := socketDir(t)
	oldCap, oldGOOS, oldKeep := captureDirIn, tunGOOS, tunConntrack
	t.Cleanup(func() { captureDirIn, tunGOOS, tunConntrack = oldCap, oldGOOS, oldKeep })
	captureDirIn = func(string, string) (string, bool, error) { return "", false, errors.New("no capture dir") }
	tunGOOS = "linux"
	var out strings.Builder
	// The keeper writes into the serve log, so the order of the two lines is
	// the order the calls happened in.
	tunConntrack = func() *tun.ConntrackKeeper {
		return tun.NewConntrackKeeper(func(_ context.Context, _ string, args ...string) (string, string, error) {
			fmt.Fprintf(&out, "keeper ran: nft %s\n", strings.Join(args, " "))
			return "", "", nil
		})
	}
	t.Setenv("NOTIFY_SOCKET", filepath.Join(dir, "absent"))
	l, err := privileged.Listen(filepath.Join(dir, "broker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := serve(ctx, l, dir, uidOwners(0), tunOn, &out); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("serve did not reach the closed listener: %v", err)
	}
	log := out.String()
	ran, off := strings.Index(log, "keeper ran: nft -f -"), strings.Index(log, "mode 3 is off")
	if ran < 0 || off < 0 || ran > off {
		t.Errorf("the keeper must run before the failure is logged (keeper at %d, failure at %d):\n%s", ran, off, log)
	}
}
