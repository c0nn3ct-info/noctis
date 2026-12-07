package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// execute runs the handler as the SCM would and returns what it reported.
func execute(t *testing.T, b *brokerService, controls ...svc.Cmd) ([]svc.State, bool, uint32) {
	t.Helper()
	old := notifyReady
	t.Cleanup(func() { notifyReady = old })
	req := make(chan svc.ChangeRequest)
	status := make(chan svc.Status, 16)
	type result struct {
		ss   bool
		code uint32
	}
	done := make(chan result, 1)
	go func() {
		ss, code := b.Execute(nil, req, status)
		done <- result{ss, code}
	}()
	var states []svc.State
	next := func() svc.State {
		select {
		case st := <-status:
			states = append(states, st.State)
			return st.State
		case <-time.After(5 * time.Second):
			t.Fatalf("no status after %v", states)
		}
		return 0
	}
	next() // StartPending
	if len(controls) > 0 {
		if next() != svc.Running {
			t.Fatalf("states %v", states)
		}
		for _, c := range controls {
			req <- svc.ChangeRequest{Cmd: c}
		}
	}
	r := <-done
	for len(status) > 0 {
		states = append(states, (<-status).State)
	}
	return states, r.ss, r.code
}

// Running is reported when the serve path is ready, a stop cancels it, and a
// clean end is exit code 0.
func TestServiceHandlerStops(t *testing.T) {
	b := &brokerService{out: io.Discard, serve: func(ctx context.Context) error {
		_ = notifyReady()
		<-ctx.Done()
		return nil
	}}
	states, ss, code := execute(t, b, svc.Stop)
	if ss || code != 0 || len(states) != 3 || states[0] != svc.StartPending || states[1] != svc.Running || states[2] != svc.StopPending {
		t.Fatalf("states %v, %v %d", states, ss, code)
	}
}

// A serve path that fails ends the service with a service-specific error, so
// the SCM's recovery actions apply.
func TestServiceHandlerFails(t *testing.T) {
	b := &brokerService{out: io.Discard, serve: func(context.Context) error { return errors.New("state directory refused") }}
	states, ss, code := execute(t, b)
	if !ss || code != serviceExitFailure || states[len(states)-1] != svc.StopPending {
		t.Fatalf("states %v, %v %d", states, ss, code)
	}
}

// A readiness that never comes still ends in Running after startTimeout, or
// the SCM could never stop the service.
func TestServiceHandlerReportsRunningLate(t *testing.T) {
	old := startTimeout
	t.Cleanup(func() { startTimeout = old })
	startTimeout = 50 * time.Millisecond
	b := &brokerService{out: io.Discard, serve: func(ctx context.Context) error { <-ctx.Done(); return nil }}
	states, ss, code := execute(t, b, svc.Shutdown)
	if ss || code != 0 || len(states) != 3 || states[1] != svc.Running {
		t.Fatalf("states %v", states)
	}
}

// TestServiceHelper is the throwaway service's body: the broker's own handler
// over a serve path that is ready at once and ends on the stop, or fails
// when told to. Run other than by the SCM it does nothing.
func TestServiceHelper(t *testing.T) {
	if ok, err := svc.IsWindowsService(); err != nil || !ok {
		t.Skip("the throwaway service's body; runs only under the SCM")
	}
	mode := ""
	if len(flag.Args()) > 0 {
		mode = flag.Args()[0]
	}
	_ = svc.Run("noctis-broker-test", &brokerService{out: io.Discard, serve: func(ctx context.Context) error {
		if mode == "fail" {
			return errors.New("told to fail")
		}
		_ = notifyReady()
		<-ctx.Done()
		if mode == "hang" {
			// A broker whose stop never ends: the SCM holds it STOP_PENDING.
			select {}
		}
		return nil
	}})
	os.Exit(0)
}

// The handler under the real SCM: Running reported, a stop ends it with exit
// code 0, and a failure ends it with the service-specific code.
func TestServiceHandlerUnderTheSCM(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs an elevated administrator")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Disconnect()
	remove := func() {
		if s, err := m.OpenService("noctis-broker-test"); err == nil {
			_, _ = s.Control(svc.Stop)
			_ = s.Delete()
			s.Close()
			time.Sleep(500 * time.Millisecond)
		}
	}
	remove()
	defer remove() // before the deferred Disconnect; a cleanup would run after it
	wait := func(s *mgr.Service, want svc.State) svc.Status {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			st, err := s.Query()
			if err == nil && st.State == want {
				return st
			}
			if time.Now().After(deadline) {
				t.Fatalf("state %+v, want %d", st, want)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	for _, mode := range []string{"stop", "fail"} {
		remove()
		s, err := m.CreateService("noctis-broker-test", exe, mgr.Config{StartType: mgr.StartManual},
			"-test.run=^TestServiceHelper$", "--", mode)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		if mode == "stop" {
			wait(s, svc.Running)
			if _, err := s.Control(svc.Stop); err != nil {
				t.Fatal(err)
			}
			if st := wait(s, svc.Stopped); st.Win32ExitCode != 0 {
				t.Errorf("clean stop exit %+v", st)
			}
		} else {
			st := wait(s, svc.Stopped)
			if st.Win32ExitCode != uint32(windows.ERROR_SERVICE_SPECIFIC_ERROR) || st.ServiceSpecificExitCode != serviceExitFailure {
				t.Errorf("failure exit %+v", st)
			}
		}
		s.Close()
	}
}

// winProcess reads a process's full image path through its handle and ends
// it through the same handle.
func TestWinProcess(t *testing.T) {
	ping := filepath.Join(os.Getenv("SystemRoot"), "System32", "PING.EXE")
	c := exec.Command(ping, "-n", "120", "127.0.0.1")
	if err := c.Start(); err != nil {
		t.Skipf("no ping.exe to stand in for the broker: %v", err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	p, err := openServiceProcess(c.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if image, err := p.Image(); err != nil || !samePath(image, ping) {
		t.Fatalf("image %q, %v; want %s", image, err, ping)
	}
	if err := p.End(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the ended process is still running")
	}
}

// Unblock's end of a service the SCM cannot stop, under the real SCM (review
// F6 1 and 6): a throwaway service whose stop hangs in STOP_PENDING, with the
// installer's kind of restart actions. Its restart actions are taken away, a
// record naming another binary ends nothing, its process is ended through a
// handle checked against the configured binary, the SCM reports it stopped,
// no replacement starts, and the actions come back as they were.
func TestEndServiceUnderTheSCM(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs an elevated administrator")
	}
	const name = "noctis-broker-test"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Disconnect()
	kill := func() {
		if rec, err := queryServiceRecord(name); err == nil && rec.PID != 0 {
			if p, err := openServiceProcess(int(rec.PID)); err == nil {
				_ = p.End(5 * time.Second)
				p.Close()
			}
		}
	}
	remove := func() {
		if s, err := m.OpenService(name); err == nil {
			_, _ = s.Control(svc.Stop)
			kill()
			_ = s.Delete()
			s.Close()
			time.Sleep(500 * time.Millisecond)
		}
	}
	remove()
	// Deferred, not a cleanup: it needs m, which the deferred Disconnect
	// closes before cleanups run.
	defer remove()
	s, err := m.CreateService(name, exe, mgr.Config{StartType: mgr.StartManual}, "-test.run=^TestServiceHelper$", "--", "hang")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	restarts := []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Second}, {Type: mgr.ServiceRestart, Delay: time.Second}}
	if err := s.SetRecoveryActions(restarts, 86400); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		t.Fatal(err)
	}
	state := func() svc.Status {
		st, err := s.Query()
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	waitFor := func(want svc.State) svc.Status {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if st := state(); st.State == want {
				return st
			} else if time.Now().After(deadline) {
				t.Fatalf("state %+v, want %d", st, want)
			}
		}
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(svc.Running)
	if _, err := s.Control(svc.Stop); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	st := waitFor(svc.StopPending)
	if st.ProcessId == 0 {
		t.Fatalf("a hung stop with no process id: %+v", st)
	}
	t.Logf("stop hangs: state %d, pid %d", st.State, st.ProcessId)

	restore, err := holdServiceRestarts(name)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.RecoveryActions(); err != nil || len(got) != 0 {
		t.Fatalf("held restart actions %v, %v", got, err)
	}

	oldRec := serviceRecord
	t.Cleanup(func() { serviceRecord = oldRec })
	// A record whose binary is not the process's image ends nothing.
	serviceRecord = func() (svcRecord, error) {
		rec, err := queryServiceRecord(name)
		rec.Program = `C:\Windows\System32\noctis-broker.exe`
		return rec, err
	}
	var out strings.Builder
	if err := endService(&out); err == nil || !strings.Contains(err.Error(), "not the service's") {
		t.Fatalf("another binary: %v", err)
	}
	if st := state(); st.State != svc.StopPending || st.ProcessId == 0 {
		t.Fatalf("ended on a mismatch: %+v", st)
	}
	serviceRecord = func() (svcRecord, error) { return queryServiceRecord(name) }
	if rec, _ := serviceRecord(); !samePath(rec.Program, exe) {
		t.Fatalf("configured binary %q, want %s", rec.Program, exe)
	}
	if err := endService(&out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	t.Log(strings.TrimSpace(out.String()))
	if st := state(); st.State != svc.Stopped {
		t.Fatalf("after the end: %+v", st)
	}
	// The SCM's restart would come 1 s after the failure.
	time.Sleep(4 * time.Second)
	if st := state(); st.State != svc.Stopped {
		t.Fatalf("the SCM started a replacement with its restart held: %+v", st)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	got, err := s.RecoveryActions()
	if err != nil || len(got) != len(restarts) || got[0] != restarts[0] || got[1] != restarts[1] {
		t.Fatalf("restored actions %v, %v; want %v", got, err, restarts)
	}
	if p, err := s.ResetPeriod(); err != nil || p != 86400 {
		t.Fatalf("restored reset period %d, %v", p, err)
	}
	time.Sleep(2 * time.Second)
	if st := state(); st.State != svc.Stopped {
		t.Fatalf("putting the actions back started it: %+v", st)
	}
}
