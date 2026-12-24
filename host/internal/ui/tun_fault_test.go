package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/present"
	"noctis/internal/privileged"
)

func ctrlC(m Model) (Model, tea.Cmd) {
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	return next.(Model), cmd
}

// Leaving while blocked is a restore — the session's end takes the capture
// down — so ctrl+c and q ask the restore question first. Yes restores and then
// leaves; a second ctrl+c while it is asked leaves anyway.
func TestQuitWhileBlockedAsksFirst(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	m, cmd := ctrlC(m)
	if cmd != nil || m.confirm != confirmQuitRestore || m.quitting {
		t.Fatalf("ctrl+c under the block: confirm %v, quitting %v", m.confirm, m.quitting)
	}
	frame := m.render()
	if !strings.Contains(frame, "Restoring sends traffic outside the tunnel.") || !strings.Contains(frame, "[Restore and quit  y]") {
		t.Errorf("the quit question:\n%s", frame)
	}
	m, _ = press(m, "n")
	if m.confirm != confirmNone || !m.tunBlocked() {
		t.Fatal("n did not back out to the block")
	}
	// The second ctrl+c, with the question up, is the way out regardless.
	m, _ = ctrlC(m)
	forced, cmd := ctrlC(m)
	if !forced.quitting || cmd == nil || svc.restores != 0 {
		t.Errorf("a second ctrl+c did not leave: quitting %v", forced.quitting)
	}
	// q asks too, and yes restores, then leaves, and says so after.
	m, _ = press(m, "n")
	m, _ = press(m, "q")
	if m.confirm != confirmQuitRestore {
		t.Fatalf("q under the block: confirm %v", m.confirm)
	}
	m, cmd = press(m, "y")
	if cmd == nil || !m.tunBusy || m.quitting {
		t.Fatal("yes did not restore first")
	}
	// While it runs, another yes does not start a second one.
	m.confirm = confirmQuitRestore
	if again, c := press(m, "y"); c != nil || again.confirm != confirmQuitRestore {
		t.Error("a second restore went out")
	}
	m.confirm = confirmNone
	next, quit := m.Update(cmd())
	m = next.(Model)
	if svc.restores != 1 || !m.quitting || quit == nil || !m.RestoredOnQuit() {
		t.Errorf("after the restore: restores %d, quitting %v, reported %v", svc.restores, m.quitting, m.RestoredOnQuit())
	}
}

// A restore on the way out that the broker could not finish does not leave:
// the filter is still up, and the reader is shown so.
func TestQuitRestoreFailedStays(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	svc.restoreErr = fmt.Errorf("%w: the anchor would not flush", privileged.ErrRestoreFailed)
	svc.tunState = privileged.TUNInfo{Gen: 3, Phase: privileged.PhaseBlocked}
	m, _ = ctrlC(m)
	m, cmd := press(m, "y")
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.quitting || m.RestoredOnQuit() || !m.tunRestoreFailed || !strings.Contains(m.render(), "noctis recover") {
		t.Errorf("a failed restore on the way out: quitting %v, failed %v", m.quitting, m.tunRestoreFailed)
	}
	// ctrl+c with no block is the plain interrupt, as ever.
	plain := base(plainASCII, 80, 24)
	if q, _ := ctrlC(plain); !q.quitting {
		t.Error("ctrl+c without a block did not leave")
	}
}

// A capture that goes off under a live session, without this interface having
// restored it, is its own red state: traffic is outside the tunnel, so the
// session must not go on looking captured. Disconnect ends it; Retry ends it
// and connects the server again, for a new capture.
func TestCaptureEndedUnexpectedly(t *testing.T) {
	m, _ := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseOff, 5)
	if !m.tunEnded() || !m.overlayOpen() || !m.destructive() {
		t.Fatal("an unexpected off did not say so")
	}
	frame := m.render()
	for _, want := range []string{"The capture ended - traffic is no longer tunnelled.", "[Disconnect  x]", "[Retry  Enter]"} {
		if !strings.Contains(frame, want) {
			t.Errorf("ended frame lacks %q:\n%s", want, frame)
		}
	}
	for _, status := range []string{m.headerStatus(), m.compactStatus()} {
		if status != "nl-ams-1 · capture ended" || strings.Contains(status, "whole machine") {
			t.Errorf("ended status = %q", status)
		}
	}
	// The screen's own keys are held.
	if held, cmd := press(m, "2"); cmd != nil || held.screen != m.screen {
		t.Error("a screen key acted over the ended state")
	}
	retry, cmd := press(m, "enter")
	if cmd == nil || retry.pendingConnect != "aaaa1111" || !retry.tunBusy {
		t.Errorf("retry: pending %q", retry.pendingConnect)
	}
	if _, again := press(retry, "enter"); again != nil {
		t.Error("a second retry went out while the first ran")
	}
	if disc, cmd := press(m, "x"); cmd == nil || disc.pendingConnect != "" {
		t.Error("x did not disconnect")
	}
	if quit, _ := press(m, "q"); quit.confirm != confirmQuit {
		t.Errorf("q over the ended state: confirm %v", quit.confirm)
	}
	// Off after a restore this interface made is the restore, not an ending.
	r, svc := modeThree(t, plainASCII)
	r, _ = phase(r, privileged.PhaseBlocked, 2)
	r, _ = press(r, "R")
	r, cmd = press(r, "y")
	next, _ := r.Update(cmd())
	r = next.(Model)
	r, _ = phase(r, privileged.PhaseOff, 3)
	if svc.restores != 1 || r.tunEnded() || r.overlayOpen() {
		t.Error("our own restore read as the capture ending")
	}
	// The rich chrome draws it too.
	rich, _ := modeThree(t, richDark)
	rich, _ = phase(rich, privileged.PhaseOff, 5)
	if got := xansi.Strip(rich.render()); !strings.Contains(got, "traffic is no longer tunnelled") || !strings.Contains(got, "capture ended") {
		t.Errorf("rich ended frame:\n%s", got)
	}
}

// A fault arriving closes a question asked of the machine before it: the
// answer would act on a state that has gone. Its own questions stay.
func TestFaultClosesOtherConfirms(t *testing.T) {
	m, _ := modeThree(t, plainASCII)
	m.confirm = confirmRemove
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	if m.confirm != confirmNone {
		t.Errorf("a remove question survived the block: %v", m.confirm)
	}
	m.confirm = confirmRestoreTUN
	m, _ = phase(m, privileged.PhaseBlocked, 3)
	if m.confirm != confirmRestoreTUN {
		t.Error("the block closed its own question")
	}
	e, _ := modeThree(t, plainASCII)
	e.confirm = confirmRemove
	e, _ = phase(e, privileged.PhaseOff, 2)
	if e.confirm != confirmNone {
		t.Errorf("a remove question survived the capture ending: %v", e.confirm)
	}
	e.confirm = confirmQuit
	e, _ = phase(e, privileged.PhaseOff, 3)
	if e.confirm != confirmQuit {
		t.Error("the quit question was closed")
	}
}

// Below the minimum frame the fault takes the replacement screen's first line,
// naming the keys that act there — and they do.
func TestFaultOnTheSmallScreen(t *testing.T) {
	m, _ := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	m = m.WithSize(50, 10)
	if got := m.render(); !strings.HasPrefix(got, "Traffic blocked - Enter retry - R restore - q quit") {
		t.Errorf("small blocked screen:\n%s", got)
	}
	if next, cmd := press(m, "enter"); cmd == nil || !next.tunBusy {
		t.Error("enter did not retry on the small screen")
	}
	if next, _ := press(m, "R"); next.confirm != confirmRestoreTUN {
		t.Error("R did not ask on the small screen")
	}
	if _, cmd := press(m, "d"); cmd != nil {
		t.Error("an unnamed key acted on the small screen")
	}
	e, _ := modeThree(t, plainASCII)
	e, _ = phase(e, privileged.PhaseOff, 2)
	e = e.WithSize(50, 10)
	if got := e.render(); !strings.HasPrefix(got, "Capture ended - Enter retry - x disconnect") {
		t.Errorf("small ended screen:\n%s", got)
	}
	// Not under a fault, enter does nothing on the small screen, as before.
	plain := base(plainASCII, 50, 10)
	if _, cmd := press(plain, "enter"); cmd != nil {
		t.Error("enter acted on the small screen with no fault")
	}
}

// The rich keybar under a fault's layer says the layer's keys, not the
// backdrop's, which the layer holds.
func TestFaultKeybarSaysTheLayersKeys(t *testing.T) {
	m, _ := modeThree(t, richDark)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	bar := xansi.Strip(m.richKeybar())
	if !strings.Contains(bar, "R restore network") || !strings.Contains(bar, "↵ retry") || strings.Contains(bar, "connect") {
		t.Errorf("keybar under the block = %q", bar)
	}
	// The recovering status line has the room for the whole sentence.
	f, _ := modeThree(t, plainASCII)
	f, _ = phase(f, privileged.PhaseRecovering, 2)
	if got := f.statusLine(); !strings.Contains(got, "Reconnecting to the privileged component…") {
		t.Errorf("recovering status line = %q", got)
	}
}

// F6: a failed DNS write is on the status line while the capture is active, as
// the broker sanitised it and again here, and it goes when the next state has none.
func TestDNSWarningIsShownWhileActive(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	svc.watchInfo = privileged.TUNInfo{Gen: 2, Phase: privileged.PhaseActive, Warning: "no DNS \x1b[31mfor you"}
	next, _ := m.Update(m.tunWatchCmd(m.tunWatchID, 1)())
	m = next.(Model)
	if got := m.statusLine(); !strings.Contains(got, "no DNS for you") || strings.Contains(got, "\x1b") {
		t.Errorf("status line = %q", got)
	}
	svc.watchInfo = privileged.TUNInfo{Gen: 3, Phase: privileged.PhaseActive}
	next, _ = m.Update(m.tunWatchCmd(m.tunWatchID, 2)())
	if got := next.(Model).statusLine(); strings.Contains(got, "no DNS") {
		t.Errorf("an old warning outlived the state that had it: %q", got)
	}
}

// F7: the capture going off while a restore of this interface's is under way is
// that restore, even when the watch says so before the restore's own answer
// arrives. It is never shown as a capture that ended under the session.
func TestRestoreInFlightIsNotAnEnd(t *testing.T) {
	for _, quit := range []bool{false, true} {
		m, _ := modeThree(t, plainASCII)
		m, _ = phase(m, privileged.PhaseBlocked, 2)
		if quit {
			m, _ = press(m, "q")
		} else {
			m, _ = press(m, "R")
		}
		m, cmd := press(m, "y")
		if cmd == nil || !m.tunRestoring {
			t.Fatalf("quit %v: the restore went out unmarked", quit)
		}
		m, _ = phase(m, privileged.PhaseOff, 3) // the watch is first
		if m.tunEnded() || strings.Contains(m.render(), "The capture ended") {
			t.Fatalf("quit %v: a restore in flight was shown as an end:\n%s", quit, m.render())
		}
		next, _ := m.Update(tunDoneMsg{restore: true, quit: quit})
		m = next.(Model)
		if m.tunRestoring || m.tunEnded() {
			t.Errorf("quit %v: after the restore: restoring %v, ended %v", quit, m.tunRestoring, m.tunEnded())
		}
	}
	// A restore that failed is no longer in flight: an off afterwards, which
	// the interface did not ask for, is an end again.
	m, _ := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	m, _ = press(m, "R")
	m, _ = press(m, "y")
	next, _ := m.Update(tunDoneMsg{restore: true, err: privileged.ErrRestoreFailed})
	m = next.(Model)
	m, _ = phase(m, privileged.PhaseOff, 3)
	if m.tunRestoring || !m.tunEnded() {
		t.Errorf("after a failed restore: restoring %v, ended %v", m.tunRestoring, m.tunEnded())
	}
}

// F8: why the session's last attempt to get back to a restarted broker failed
// is shown, sanitised: on the status line while it is still reconnecting, and
// in the block's notes once it is blocked. A reason of the interface's own (a
// retry's refusal) is not overwritten by it.
func TestReconnectFailureIsShown(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	svc.tunWatched = true
	svc.watchedTUN = app.TUNWatch{Err: errors.New("dial \x1b[31munix\x1b[0m: no such file")}
	svc.watchInfo = privileged.TUNInfo{Gen: 2, Phase: privileged.PhaseRecovering}
	msg := m.tunWatchCmd(m.tunWatchID, 1)()
	next, _ := m.Update(msg)
	m = next.(Model)
	if got := m.statusLine(); !strings.Contains(got, "Reconnecting to the privileged component…") ||
		!strings.Contains(got, "no such file") || strings.Contains(got, "\x1b[31m") {
		t.Errorf("recovering status line = %q", got)
	}
	svc.watchInfo = privileged.TUNInfo{Gen: 3, Phase: privileged.PhaseBlocked}
	next, _ = m.Update(m.tunWatchCmd(m.tunWatchID, 2)())
	m = next.(Model)
	if !strings.Contains(m.render(), "dial unix: no such file") || m.tunDetail != present.Line("dial \x1b[31munix\x1b[0m: no such file") {
		t.Errorf("the block does not say why:\n%s", m.render())
	}
	// A retry's own refusal stays what the block says.
	m.tunDetail = "the capture core exited"
	next, _ = m.Update(m.tunWatchCmd(m.tunWatchID, 3)())
	if got := next.(Model).tunDetail; got != "the capture core exited" {
		t.Errorf("the reconnect's reason replaced the retry's: %q", got)
	}
	// A reconnect that went through clears it.
	svc.watchedTUN = app.TUNWatch{}
	svc.watchInfo = privileged.TUNInfo{Gen: 4, Phase: privileged.PhaseActive}
	next, _ = m.Update(m.tunWatchCmd(m.tunWatchID, 3)())
	if got := next.(Model); got.tunDetail != "" || strings.Contains(got.statusLine(), "no such file") {
		t.Errorf("an old reason outlived a resume: %q", got.tunDetail)
	}
}

// F9: a forced quit while blocked — the second ctrl+c — is a restore the
// interface did not make itself, and the launcher says how it went; any other
// quit is not.
func TestForcedQuitWhileBlockedIsReported(t *testing.T) {
	m, _ := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	m, _ = ctrlC(m)
	m, _ = ctrlC(m)
	if !m.quitting || !m.ForcedRestoreOnQuit() || m.RestoredOnQuit() {
		t.Errorf("forced quit: quitting %v, forced %v", m.quitting, m.ForcedRestoreOnQuit())
	}
	m, _ = modeThree(t, plainASCII)
	m, _ = ctrlC(m)
	if !m.quitting || m.ForcedRestoreOnQuit() {
		t.Errorf("an ordinary quit reported a forced restore")
	}
}
