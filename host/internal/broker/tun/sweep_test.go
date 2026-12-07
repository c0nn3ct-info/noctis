package tun

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"noctis/internal/privileged"
)

const (
	testCore = "/Library/Application Support/Noctis/cores/sing-box"
	testDir  = "/Library/Application Support/Noctis/capture"
)

// psOutput is shaped like `ps -axww -o pid=,uid=,command=` on macOS: the pid
// right-aligned, the uid, then the whole command line, spaces in paths and all.
var psOutput = strings.Join([]string{
	"    1     0 /sbin/launchd",
	"  412     0 " + testCore + " run -c " + testDir + "/capture.json -D " + testDir,
	"  413   501 " + testCore + " run -c " + testDir + "/capture.json -D " + testDir,        // a user's copy
	"  414     0 " + testCore + "-dev run -c " + testDir + "/capture.json -D " + testDir,    // a similar name
	"  415     0 " + testCore + " run -c /tmp/x/capture.json -D /tmp/x",                     // another -D
	"  416     0 " + testCore + " run -c " + testDir + "2/capture.json -D " + testDir + "2", // a -D that only starts the same
	"  417   501 /usr/bin/vim " + testCore + " -D " + testDir,                               // names the core, is not it
	"  418     0 " + testCore + " run -D " + testDir + " -c " + testDir + "/capture.json",   // -D not last
	"",
	"garbage line",
}, "\n")

func TestOrphansMatchesOnlyRootsCoreInItsDir(t *testing.T) {
	got := orphans(psOutput, testCore, testDir, 0)
	if fmt.Sprint(got) != "[412 418]" {
		t.Fatalf("matched %v, want [412 418]", got)
	}
	if got := orphans(psOutput, "/opt/other", testDir, 0); len(got) != 0 {
		t.Fatalf("matched %v for another core", got)
	}
	if got := orphans("  9 0 "+testCore, testCore, testDir, 0); len(got) != 0 {
		t.Fatalf("matched %v with no -D", got)
	}
}

// sweepRig is a rig whose Manager sweeps, over a fake ps and fake signals.
// killed is logged into the same event log as the filter, so a test sees the
// kill come before any flush.
type sweepSeams struct {
	mu       sync.Mutex
	alive    map[int]bool
	stubborn bool // a killed pid stays alive
}

func (s *sweepSeams) install(t *testing.T, ev *events) {
	t.Helper()
	oldK, oldA := killPid, pidAlive
	t.Cleanup(func() { killPid, pidAlive = oldK, oldA })
	killPid = func(pid int) {
		ev.add(fmt.Sprintf("kill:%d", pid))
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.stubborn {
			delete(s.alive, pid)
		}
	}
	pidAlive = func(pid int) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.alive[pid]
	}
}

func (s *sweepSeams) setStubborn(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stubborn = v
	if !v {
		s.alive = map[int]bool{}
	}
}

func sweeping(t *testing.T, dir string, ps Runner) (*rig, *sweepSeams) {
	t.Helper()
	unixPS(t)
	r := newRig(t, dir, func(c *ManagerConfig) {
		c.CaptureCore, c.CaptureDir, c.PS = testCore, testDir, ps
	})
	s := &sweepSeams{alive: map[int]bool{412: true, 418: true}}
	s.install(t, r.ev)
	return r, s
}

// unixPS makes the orphan sweep read ps's form on every OS, with a short wait:
// the Manager's logic is what is tested, not the platform's process list
// (capture_proc_windows_test.go reads the real one on Windows).
func unixPS(t *testing.T) {
	t.Helper()
	old, oldArgs, oldIn := orphanWait, psArgs, orphansIn
	orphanWait = 30 * time.Millisecond
	psArgs, orphansIn = unixPSArgs, psOrphans
	t.Cleanup(func() { orphanWait, psArgs, orphansIn = old, oldArgs, oldIn })
}

func psSays(out string, err error) Runner {
	return func(_ context.Context, _ string, args ...string) (string, string, error) {
		if strings.Join(args, " ") != "-axww -o pid=,uid=,command=" {
			return "", "", fmt.Errorf("ps called with %v", args)
		}
		return out, "ps: \x1b[31mno\x1b[0m", err
	}
}

// A left-over core is killed, and seen gone, before the stray anchor is
// flushed.
func TestRecoverSweepsOrphansBeforeFlushing(t *testing.T) {
	r, _ := sweeping(t, "", psSays(psOutput, nil))
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "sweep then flush", r.ev.list(), []string{"kill:412", "kill:418", "pf.flush"})
	if !strings.Contains(r.reports(), "killed 2 left-over capture core(s)") {
		t.Fatalf("report %q", r.reports())
	}
	if r.m.State().Phase != privileged.PhaseOff {
		t.Fatal("not off")
	}
}

// The sweep comes before the grace too: a resume never starts a second core
// beside the old one.
func TestRecoverSweepsBeforeTheGrace(t *testing.T) {
	first := newRig(t, "", nil)
	first.start()
	r, _ := sweeping(t, first.dir, psSays(psOutput, nil))
	if err := r.m.Recover(nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "sweep then hold", r.ev.list(), []string{"kill:412", "kill:418", "pf.enable", "pf.load:none", "pf.hooked", "j:blocked"})
	if r.m.State().Phase != privileged.PhaseRecovering {
		t.Fatal("not recovering")
	}
}

// A core that will not die, or a process list that cannot be read, keeps the
// filter and blocks: nothing is flushed, nothing starts. The recover op runs
// the whole recovery again.
func TestRecoverOrphanThatSurvivesKeepsFilter(t *testing.T) {
	r, s := sweeping(t, "", psSays(psOutput, nil))
	s.setStubborn(true)
	err := r.m.Recover(nil)
	if !errors.Is(err, privileged.ErrRestoreFailed) || !strings.Contains(err.Error(), "pid 412") {
		t.Fatalf("err %v", err)
	}
	if r.ev.has("pf.flush") || r.m.State().Phase != privileged.PhaseBlocked || !r.m.State().Pending {
		t.Fatalf("events %v, state %+v", r.ev.list(), r.m.State())
	}
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); !errors.Is(err, privileged.ErrRestoreFailed) {
		t.Fatalf("started beside a live core: %v", err)
	}
	s.setStubborn(false)
	if did, err := r.m.RetryRestore(); !did || err != nil {
		t.Fatalf("retry: %v %v", did, err)
	}
	if !r.ev.has("pf.flush") || r.m.State().Phase != privileged.PhaseOff || r.m.State().Pending {
		t.Fatalf("events %v, state %+v", r.ev.list(), r.m.State())
	}
	r.start()
}

func TestRecoverPSFailureKeepsFilter(t *testing.T) {
	r, _ := sweeping(t, "", psSays("", errors.New("exit 1")))
	err := r.m.Recover(nil)
	if !errors.Is(err, privileged.ErrRestoreFailed) || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("err %q", err)
	}
	if len(r.ev.list()) != 0 || r.m.State().Phase != privileged.PhaseBlocked {
		t.Fatalf("events %v", r.ev.list())
	}
}

// Shutdown stops the core only: the anchor stays loaded, the journal still
// says active, no token is given back, and a restarted broker can resume.
func TestShutdownStopsTheCoreOnly(t *testing.T) {
	r := newRig(t, "", nil)
	info := r.start()
	anchor := r.pf.loaded()
	n := len(r.ev.list())
	if err := r.m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	eq(t, "shutdown", r.ev.since(n), []string{"capture.stop"})
	if r.pf.loaded() != anchor || r.record().Phase != Active || r.ev.has("pf.release:1234") {
		t.Fatalf("machine changed: %v", r.ev.list())
	}
	// Its exit is not a crash, and nothing changes the machine afterwards: a
	// connection that ends now is the broker going, not its owner.
	time.Sleep(10 * time.Millisecond)
	r.m.OwnerGone(scope)
	if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); !errors.Is(err, errClosed) {
		t.Fatalf("start after shutdown: %v", err)
	}
	if err := r.m.Stop(scope); !errors.Is(err, errClosed) {
		t.Fatalf("stop after shutdown: %v", err)
	}
	if _, err := r.m.RetryRestore(); !errors.Is(err, errClosed) {
		t.Fatalf("retry after shutdown: %v", err)
	}
	eq(t, "nothing after", r.ev.since(n), []string{"capture.stop"})
	if r.m.State() != info {
		t.Fatalf("state %+v", r.m.State())
	}
	// The next broker finds what it needs to resume.
	next := newRig(t, r.dir, nil)
	if err := next.m.Recover(nil); err != nil || next.m.State().Phase != privileged.PhaseRecovering {
		t.Fatalf("recover after shutdown: %v %+v", err, next.m.State())
	}
	if got, err := next.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil || got.Gateway != info.Gateway {
		t.Fatalf("resume after shutdown: %+v %v", got, err)
	}
	if err := next.m.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownWithNoCaptureOrAFailedStop(t *testing.T) {
	r := newRig(t, "", nil)
	if err := r.m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	r = newRig(t, "", nil)
	r.next(&fakeCap{stopErr: errors.New("did not exit after SIGKILL")})
	r.start()
	if err := r.m.Shutdown(); err == nil || !strings.Contains(err.Error(), "did not exit") {
		t.Fatalf("err %v", err)
	}
}

// A capture whose stop failed is kept: a later restore stops it again before
// it waits for the route and flushes.
func TestFailedStopIsRetriedBeforeFlushing(t *testing.T) {
	t.Run("stop", func(t *testing.T) {
		r := newRig(t, "", nil)
		r.next(&fakeCap{stopErr: errors.New("did not exit")})
		r.start()
		if err := r.m.Stop(scope); !errors.Is(err, privileged.ErrRestoreFailed) {
			t.Fatalf("err %v", err)
		}
		r.cap(0).stopErr = nil
		n := len(r.ev.list())
		if did, err := r.m.RetryRestore(); !did || err != nil {
			t.Fatalf("retry %v %v", did, err)
		}
		eq(t, "retry", r.ev.since(n), stopOrder[1:])
	})
	t.Run("rollback", func(t *testing.T) {
		r := newRig(t, "", nil)
		r.next(&fakeCap{stopErr: errors.New("did not exit"), sticky: true})
		r.pf.set("load2", errors.New("bad reload"))
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); !errors.Is(err, privileged.ErrRestoreFailed) {
			t.Fatalf("err %v", err)
		}
		// The utun was recorded as soon as the core named it, so the retry
		// waits on its route, which still goes through it.
		r.cap(0).stopErr = nil
		if _, err := r.m.RetryRestore(); err == nil || !strings.Contains(err.Error(), "still goes through utun4") {
			t.Fatalf("retry over a live route: %v", err)
		}
		if r.ev.has("pf.flush") {
			t.Fatal("flushed while the route went through the capture")
		}
		// With the capture's split routes half removed (one half back on en0, the
		// other still through the utun) the route is still the capture's.
		r.probe.set(func(p *fakeProbe) { p.via, p.viaErr = "", &routeSplit{A: "en0", B: "utun4"} })
		if _, err := r.m.RetryRestore(); err == nil || !strings.Contains(err.Error(), "still goes through utun4") {
			t.Fatalf("retry over half-removed routes: %v", err)
		}
		if r.ev.has("pf.flush") {
			t.Fatal("flushed while one half of the address space still went through the capture")
		}
		// Halves that disagree without naming the utun are no route through it.
		r.probe.set(func(p *fakeProbe) { p.via, p.viaErr = "", &routeSplit{A: "en0", B: "en1"} })
		if _, err := r.m.RetryRestore(); err != nil || r.pf.loaded() != "" {
			t.Fatalf("retry: %v", err)
		}
	})
	t.Run("health", func(t *testing.T) {
		r := newRig(t, "", func(c *ManagerConfig) { c.Health = 5 * time.Millisecond })
		r.next(&fakeCap{stopErr: errors.New("did not exit")})
		r.start()
		r.cap(0).setHealth(errors.New("utun4 is gone"))
		r.waitPhase(privileged.PhaseBlocked)
		r.cap(0).stopErr = nil
		n := len(r.ev.list())
		if err := r.m.Stop(scope); err != nil {
			t.Fatal(err)
		}
		eq(t, "stop", r.ev.since(n), stopOrder)
	})
	t.Run("resume", func(t *testing.T) {
		r := newRig(t, "", nil)
		r.start()
		r.cap(0).die(nil)
		r.waitPhase(privileged.PhaseBlocked)
		r.next(&fakeCap{stopErr: errors.New("did not exit")})
		r.pf.set("load", errors.New("bad"))
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil {
			t.Fatal("retry succeeded")
		}
		r.pf.set("load", nil)
		// The held core is stopped before another starts; while it will not
		// stop, nothing starts.
		n := len(r.ev.list())
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err == nil || !strings.Contains(err.Error(), "has not stopped") {
			t.Fatalf("err %v", err)
		}
		eq(t, "held core", r.ev.since(n), []string{"capture.stop"})
		r.cap(1).stopErr = nil
		n = len(r.ev.list())
		if _, err := r.m.Start(scope, sess, spec("proxy", "respect-rules")); err != nil {
			t.Fatal(err)
		}
		eq(t, "retry", r.ev.since(n), []string{"capture.stop", "capture.start", "pf.load:utun6", "j:capture-up", "j:active"})
	})
}

func TestOrphansMatchTheCaptureUID(t *testing.T) {
	out := "  500   960 " + testCore + " run -c " + testDir + "/capture.json -D " + testDir + "\n" +
		"  501     0 " + testCore + " run -c " + testDir + "/capture.json -D " + testDir + "\n"
	if got := orphans(out, testCore, testDir, 960); fmt.Sprint(got) != "[500]" {
		t.Fatalf("uid 960 matched %v", got)
	}
	if got := orphans(out, testCore, testDir, 0); fmt.Sprint(got) != "[501]" {
		t.Fatalf("uid 0 matched %v", got)
	}
}
