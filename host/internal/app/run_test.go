package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"noctis/internal/compile"
	"noctis/internal/control"
	"noctis/internal/engine"
	"noctis/internal/observe"
	"noctis/internal/proxyenv"
)

func TestRunCommandGetsTheEnvironment(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	t.Setenv("HTTP_PROXY", "http://stale:1")
	var out, errw strings.Builder
	var ready *Running
	var events []engine.Event
	cmd := command(t, []string{"/bin/sh", "-c", `echo "$http_proxy $HTTPS_PROXY $all_proxy $no_proxy [$HTTP_PROXY]"; exit 3`},
		"expand", "$http_proxy $HTTPS_PROXY $all_proxy $no_proxy [$HTTP_PROXY]", "3")
	res, err := a.Run(context.Background(), RunInput{
		UpInput: UpInput{Ref: "Frankfurt"},
		Command: cmd,
		Stdout:  &out, Stderr: &errw,
	}, func(r *Running) { ready = r }, func(ev any) {
		if x, ok := ev.(engine.Event); ok {
			events = append(events, x)
		}
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.ExitCode != 3 || res.CoreKilled {
		t.Errorf("result = %+v", res)
	}
	if ready == nil || ready.Server != "Frankfurt" {
		t.Errorf("onReady = %+v", ready)
	}
	eps := SessionEndpoints(ready.Endpoints)
	// Windows' environment names ignore case: HTTP_PROXY is http_proxy there.
	upper := ""
	if onWindows() {
		upper = "http://" + eps.HTTP
	}
	want := "http://" + eps.HTTP + " http://" + eps.HTTP + " socks5h://" + eps.SOCKS + " localhost,127.0.0.1,::1 [" + upper + "]\n"
	if out.String() != want {
		t.Errorf("command saw %q, want %q", out.String(), want)
	}
	// The session is gone afterwards, and it was published as a run.
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("record left: %+v", l.Entries)
	}
	if ready.record.Surface != "run" || ready.record.Mode != 1 || ready.record.Label.Text != filepath.Base(cmd[0]) {
		t.Errorf("record = %+v", ready.record)
	}
	sawExit := false
	for _, ev := range events {
		if ev.Kind == engine.EventExit && ev.Wanted {
			sawExit = true
		}
	}
	if !sawExit {
		t.Errorf("events = %+v", events)
	}
}

func TestRunExitCodesAndInterrupt(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	// A clean exit is zero.
	res, err := a.Run(context.Background(), RunInput{UpInput: UpInput{Ref: "Frankfurt"}, Command: command(t, []string{"true"}, "true")}, nil, nil)
	if err != nil || res.ExitCode != 0 {
		t.Errorf("true: %+v %v", res, err)
	}
	skipOnWindows(t, "the console hands Ctrl+C to the command itself (interruptGroup is a no-op there), and a test under no console has none to hand")
	// An interrupt is passed to the command; a shell reports 128+2.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(400 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	res, err = a.Run(ctx, RunInput{UpInput: UpInput{Ref: "Frankfurt"}, Command: []string{"sleep", "30"}}, nil, nil)
	if err != nil || res.ExitCode != 130 {
		t.Errorf("interrupted: %+v %v", res, err)
	}
	if time.Since(start) > 10*time.Second {
		t.Error("the interrupt did not end the command")
	}
	// A command that ignores the interrupt is killed after the grace period.
	// The interrupt waits for the trap to be in place: one that lands before
	// the shell has read it ends the command at once, with 130.
	trapped := filepath.Join(t.TempDir(), "trapped")
	ctx, cancel = context.WithCancel(context.Background())
	go func() {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(trapped); err == nil {
				break
			}
		}
		cancel()
	}()
	res, err = a.Run(ctx, RunInput{UpInput: UpInput{Ref: "Frankfurt"}, Command: []string{"/bin/sh", "-c", "trap '' INT; : > \"$0\"; sleep 30", trapped}}, nil, nil)
	if err != nil || res.ExitCode != 137 {
		t.Errorf("stubborn: %+v %v", res, err)
	}
}

func TestRunFailures(t *testing.T) {
	a, _ := upApp(t, "sing-box")
	ctx := context.Background()
	if _, err := a.Run(ctx, RunInput{UpInput: UpInput{Ref: "Frankfurt"}}, nil, nil); !errors.Is(err, ErrNoCommand) {
		t.Errorf("no command: %v", err)
	}
	if _, err := a.Run(ctx, RunInput{UpInput: UpInput{Ref: "nope"}, Command: command(t, []string{"true"}, "true")}, nil, nil); !errors.Is(err, ErrNoMatch) {
		t.Errorf("unknown server: %v", err)
	}
	// A command that cannot start takes the session down with it.
	_, err := a.Run(ctx, RunInput{UpInput: UpInput{Ref: "Frankfurt"}, Command: []string{"/definitely/missing"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "start /definitely/missing") {
		t.Errorf("missing command: %v", err)
	}
	if l, _ := a.Status(); len(l.Entries) != 0 {
		t.Errorf("record left after a failed start: %+v", l.Entries)
	}
	// A core that dies while the command runs is reported through onEvent
	// and the command still finishes on its own terms.
	t.Setenv("NOCTIS_FAKE_MODE", "exit-after-ready")
	var died bool
	res, err := a.Run(ctx, RunInput{UpInput: UpInput{Ref: "Frankfurt"}, Command: command(t, []string{"sleep", "1"}, "sleep", "1")}, nil, func(ev any) {
		if x, ok := ev.(engine.Event); ok && x.Kind == engine.EventExit && !x.Wanted {
			died = true
		}
	})
	if err != nil || res.ExitCode != 0 || !died {
		t.Errorf("core died: %+v %v died=%v", res, err, died)
	}
	// A core that ignores the stop is killed, and the result says so.
	t.Setenv("NOCTIS_FAKE_MODE", "ignore-term")
	res, err = a.Run(ctx, RunInput{UpInput: UpInput{Ref: "Frankfurt"}, Command: command(t, []string{"true"}, "true")}, nil, nil)
	if err != nil || !res.CoreKilled {
		t.Errorf("stubborn core: %+v %v", res, err)
	}
}

// exitWith runs this test binary as a child that exits with code: a child
// every OS can run, where /bin/sh is unix-only.
func exitWith(code string) error {
	cmd := exec.Command(os.Args[0], "-test.run=^TestExitCode$")
	cmd.Env = append(os.Environ(), "NOCTIS_EXIT_HELPER="+code)
	return cmd.Run()
}

func TestExitCode(t *testing.T) {
	if code := os.Getenv("NOCTIS_EXIT_HELPER"); code != "" {
		n, _ := strconv.Atoi(code)
		os.Exit(n)
	}
	if exitCode(nil) != 0 || exitCode(errors.New("plain")) != 1 {
		t.Error("nil / plain")
	}
	if err := exitWith("7"); exitCode(err) != 7 {
		t.Errorf("exit 7 -> %d (%v)", exitCode(err), err)
	}
	// A normal exit carries no signal.
	var exit *exec.ExitError
	if err := exitWith("2"); !errors.As(err, &exit) {
		t.Fatalf("no ExitError: %v", err)
	}
	if _, ok := signalOf(exit); ok {
		t.Error("a status exit read as a signal")
	}
	if commandLabel(nil) != "" || commandLabel([]string{"/usr/bin/curl", "-s"}) != "curl" || commandLabel([]string{`C:\tools\curl.exe`}) != "curl.exe" {
		t.Error("commandLabel")
	}
}

func TestSessionEndpoints(t *testing.T) {
	eps := SessionEndpoints([]compile.Endpoint{
		{Kind: compile.EndpointSOCKS, Listen: "127.0.0.1", Port: 1},
		{Kind: compile.EndpointHTTP, Listen: "127.0.0.1", Port: 2},
		{Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 3},
		{Kind: compile.EndpointTUN},
	})
	if eps != (proxyenv.Endpoints{HTTP: "127.0.0.1:2", SOCKS: "127.0.0.1:1"}) {
		t.Errorf("first of each wins: %+v", eps)
	}
	if got := SessionEndpoints([]compile.Endpoint{{Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 9}}); got.HTTP != "127.0.0.1:9" || got.SOCKS != "127.0.0.1:9" {
		t.Errorf("mixed: %+v", got)
	}
}

func TestLiveSession(t *testing.T) {
	a, _ := subsApp(t)
	if _, err := a.LiveSession(""); !errors.Is(err, ErrNoLiveSession) {
		t.Errorf("none: %v", err)
	}
	reg := observe.Open(a.Dirs.Run)
	me := os.Getpid()
	write := func(id string, pid int, lifecycle string) {
		if err := reg.Write(&observe.Record{SessionID: id, Surface: "system", Owner: observe.Owner{PID: pid, StartedAt: time.Now().Unix()}, Lifecycle: lifecycle,
			Endpoints: []compile.Endpoint{{Kind: compile.EndpointMixed, Listen: "127.0.0.1", Port: 1080}}, StartedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	write("aaaa0000-0000-4000-8000-000000000000", me, observe.Active)
	write("bbbb0000-0000-4000-8000-000000000000", 9999999, observe.Active) // stale
	write("cccc0000-0000-4000-8000-000000000000", me, observe.Stopping)    // not ready
	rec, err := a.LiveSession("")
	if err != nil || rec.SessionID != "aaaa0000-0000-4000-8000-000000000000" {
		t.Errorf("one live: %+v %v", rec, err)
	}
	write("dddd0000-0000-4000-8000-000000000000", me, observe.Active)
	if _, err := a.LiveSession(""); !errors.Is(err, ErrManySessions) {
		t.Errorf("two live: %v", err)
	}
	if rec, err := a.LiveSession("dddd"); err != nil || rec.SessionID[:4] != "dddd" {
		t.Errorf("by prefix: %+v %v", rec, err)
	}
	if _, err := a.LiveSession("bbbb"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("stale by prefix: %v", err)
	}
	// An unreadable registry is an error, not "no session".
	dirs := *a.Dirs
	file := filepath.Join(t.TempDir(), "run")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dirs.Run = file
	broken := &App{Dirs: &dirs}
	if _, err := broken.LiveSession(""); err == nil {
		t.Error("an unreadable registry read as empty")
	}
}

func TestRunMailboxInterrupt(t *testing.T) {
	skipOnWindows(t, "interruptGroup is a no-op there: a stop request ends the command's job instead (TestRunStoppedByRequest, TestStopRequestEndsTheJob)")
	a, _ := upApp(t, "sing-box")
	original := interruptOnRequest
	defer func() { interruptOnRequest = original }()
	var sent bool
	interruptOnRequest = func(cmd *exec.Cmd, job commandJob) bool {
		sent = true
		return original(cmd, job)
	}
	requests := make(chan control.Request, 1)
	requests <- control.Request{Type: "stop"}
	res, err := a.Run(context.Background(), RunInput{
		UpInput: UpInput{Ref: "Frankfurt"}, Command: []string{"sleep", "10"},
	}, func(r *Running) { r.StopRequests = requests }, nil)
	if err != nil || !sent || res.ExitCode != 130 || res.StopEnded {
		t.Fatalf("run = %+v, %v; request sent %v", res, err, sent)
	}
}
