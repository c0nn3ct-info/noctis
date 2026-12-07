package main

import (
	"fmt"
	"strings"
	"testing"

	"noctis/internal/privileged"
)

// Leaving a blocked session is a restore, so q and going back ask the restore
// question first; a no keeps the block, a yes restores and then leaves.
func TestPlainLeavingABlockAsksFirst(t *testing.T) {
	blocked := func() []privileged.TUNPhase {
		return []privileged.TUNPhase{privileged.PhaseBlocked, privileged.PhaseBlocked, privileged.PhaseBlocked}
	}
	tun := &fakeTUN{phases: blocked()}
	p, out := plainWith("q", "n", "", "y")
	if !p.waitSession(tun) || tun.restores != 1 {
		t.Fatalf("restores %d:\n%s", tun.restores, out)
	}
	if strings.Count(out.String(), "Restoring sends traffic outside the tunnel.") != 2 || !strings.Contains(out.String(), "Network restored") {
		t.Errorf("leaving the block:\n%s", out)
	}
	// A q that was answered yes leaves the manager too.
	p, _ = plainWith("q", "y")
	if !p.waitSession(&fakeTUN{phases: blocked()}) || !p.done {
		t.Error("a q answered yes did not leave")
	}
	// A restore on the way out that fails keeps the session.
	tun = &fakeTUN{phases: blocked(), restoreErr: fmt.Errorf("%w: stuck", privileged.ErrRestoreFailed)}
	p, out = plainWith("q", "y")
	if p.waitSession(tun) || !strings.Contains(out.String(), "noctis recover") {
		t.Errorf("a failed restore on the way out:\n%s", out)
	}
}

// Enter at the stop prompt stops the session; if the capture is blocked by
// then, that is a restore, and it is asked first.
func TestPlainStopWhileBlockedAsksFirst(t *testing.T) {
	tun := &fakeTUN{phases: []privileged.TUNPhase{privileged.PhaseActive, privileged.PhaseBlocked}}
	p, out := plainWith("", "y")
	if !p.waitSession(tun) || tun.restores != 1 {
		t.Fatalf("restores %d:\n%s", tun.restores, out)
	}
	tun = &fakeTUN{phases: []privileged.TUNPhase{privileged.PhaseActive, privileged.PhaseBlocked, privileged.PhaseActive, privileged.PhaseActive}}
	p, out = plainWith("", "n", "")
	if p.waitSession(tun) || tun.restores != 0 || !strings.Contains(out.String(), "Restoring sends traffic") {
		t.Errorf("a declined stop:\n%s", out)
	}
	// A capture that ended under the session is said at the check.
	p, out = plainWith("")
	if p.waitSession(&fakeTUN{phases: []privileged.TUNPhase{privileged.PhaseOff}}) || !strings.Contains(out.String(), "no longer tunnelled") {
		t.Errorf("an ended capture:\n%s", out)
	}
	// With the input gone at the stop prompt, nobody is asked.
	p, _ = plainWith()
	if p.waitSession(&fakeTUN{phases: []privileged.TUNPhase{privileged.PhaseActive, privileged.PhaseBlocked}}) {
		t.Error("a closed input restored")
	}
}
