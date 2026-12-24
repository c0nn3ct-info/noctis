package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/present"
	"noctis/internal/privileged"
)

// The fake service's mode-3 controls.
func (f *fakeService) TUNState() (privileged.TUNInfo, error) { return f.tunState, f.tunErr }

func (f *fakeService) WatchTUN(since uint64, _ time.Duration) (privileged.TUNInfo, error) {
	f.watched = append(f.watched, since)
	return f.watchInfo, f.watchErr
}

func (f *fakeService) RetryTUN() error {
	f.retries++
	return f.retryErr
}

func (f *fakeService) RestoreTUN() error {
	f.restores++
	return f.restoreErr
}

func (f *fakeService) TUNWatched() (app.TUNWatch, bool) { return f.watchedTUN, f.tunWatched }

// modeThree is a model owning a live mode-3 session whose watch is armed, and
// the commands the connect returned.
func modeThree(t *testing.T, prof present.Profile) (Model, *fakeService) {
	t.Helper()
	svc := &fakeService{tunOK: true}
	m := base(prof, 80, 24).WithService(svc).WithConfig(noTest)
	c := newFakeConn("nl-ams-1")
	c.meta.Mode, c.meta.ID, c.meta.ServerID = 3, "sess-3", "aaaa1111"
	next, cmd := m.Update(connectedMsg{conn: c})
	m = next.(Model)
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("a mode-3 connect did not arm the watch beside the stream: %T", cmd())
	}
	svc.watchInfo = privileged.TUNInfo{Gen: 1, Phase: privileged.PhaseActive}
	msg := batch[1]()
	if w, ok := msg.(tunWatchMsg); !ok || w.id != "sess-3" || len(svc.watched) != 1 || svc.watched[0] != 0 {
		t.Fatalf("the first watch = %#v, since %v", msg, svc.watched)
	}
	next, _ = m.Update(msg)
	return next.(Model), svc
}

// phase delivers a watch answer for the model's session and returns the model
// and the re-armed command.
func phase(m Model, p privileged.TUNPhase, gen uint64) (Model, tea.Cmd) {
	next, cmd := m.Update(tunWatchMsg{id: m.connMeta.ID, info: privileged.TUNInfo{Gen: gen, Phase: p}})
	return next.(Model), cmd
}

func press(m Model, k string) (Model, tea.Cmd) {
	key, _ := keyFromToken(k)
	next, cmd := m.Update(key)
	return next.(Model), cmd
}

// A capture that stopped is said so, over whatever screen was up, with the two
// ways out — and the watch is re-armed from the generation it read.
func TestBlockedPhaseShowsRetryRestore(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	if strings.Contains(m.render(), "Traffic is blocked") {
		t.Fatal("an active capture showed the blocked state")
	}
	m, cmd := phase(m, privileged.PhaseBlocked, 2)
	if cmd == nil {
		t.Fatal("the watch was not re-armed")
	}
	cmd()
	if got := svc.watched[len(svc.watched)-1]; got != 2 {
		t.Errorf("re-armed since %d, want 2", got)
	}
	frame := m.render()
	for _, want := range []string{"Traffic is blocked: the capture stopped.", "[Retry  Enter]", "[Restore network  R]"} {
		if !strings.Contains(frame, want) {
			t.Errorf("blocked frame lacks %q:\n%s", want, frame)
		}
	}
	// The block owns the keyboard: the screen's own keys do nothing, x does not
	// slip a disconnect past the warning, and Esc does not hide it.
	for _, k := range []string{"x", "esc", "2", "d"} {
		next, cmd := press(m, k)
		if cmd != nil || !next.tunBlocked() || next.screen != m.screen || next.confirm != confirmNone {
			t.Errorf("%s acted under the block", k)
		}
	}
	// The header says it too, in the rich frame's short form.
	if got := m.compactStatus(); !strings.Contains(got, "traffic blocked") {
		t.Errorf("compact status = %q", got)
	}
	if got := m.headerStatus(); !strings.Contains(got, "traffic blocked") {
		t.Errorf("header status = %q", got)
	}
	// A click on a button presses its key.
	b := m.buttons()
	if len(b) != 2 || b[0].variant != btnRed || b[1].variant != btnGreen || !m.destructive() || !m.overlayOpen() {
		t.Fatalf("blocked buttons = %+v", b)
	}
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 1 + m.buttonWidth(b[0]) + 3, Y: m.height - 1})
	if !next.(Model).tunBusy {
		t.Error("clicking Retry did not retry")
	}
}

// Restoring sends traffic outside the tunnel, so it asks first, and the safe
// answer is the default.
func TestRestoreAsksFirst(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	m, cmd := press(m, "R")
	if cmd != nil || m.confirm != confirmRestoreTUN {
		t.Fatalf("R did not ask: confirm %v", m.confirm)
	}
	frame := m.render()
	if !strings.Contains(frame, "Restoring sends traffic outside the tunnel.") || !strings.Contains(frame, "[Restore network  y]") {
		t.Errorf("restore confirmation:\n%s", frame)
	}
	// Enter backs out to the block, and nothing was restored.
	m, cmd = press(m, "enter")
	if cmd != nil || m.confirm != confirmNone || !m.tunBlocked() || svc.restores != 0 {
		t.Fatalf("enter restored: %d", svc.restores)
	}
	m, _ = press(m, "R")
	m, cmd = press(m, "y")
	if cmd == nil || !m.tunBusy {
		t.Fatal("y did not restore")
	}
	// While it runs, the controls wait.
	if _, again := press(m, "enter"); again != nil {
		t.Error("a retry went out while a restore was running")
	}
	if !strings.Contains(m.render(), "Working") {
		t.Errorf("a running restore says nothing:\n%s", m.render())
	}
	done := cmd()
	if svc.restores != 1 {
		t.Fatalf("restores = %d", svc.restores)
	}
	next, _ := m.Update(done)
	m = next.(Model)
	if m.tunBlocked() || m.tunBusy || !strings.Contains(m.flash, "Network restored") {
		t.Errorf("after a restore: blocked %v, busy %v, flash %q", m.tunBlocked(), m.tunBusy, m.flash)
	}
}

// A retry brings the capture back and the block goes; the watch's next answer
// is the authority, but the state is read at once so the frame does not wait on
// it.
func TestRetryClearsBlocked(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	m, cmd := press(m, "enter")
	if cmd == nil || !m.tunBusy {
		t.Fatal("enter did not retry")
	}
	svc.tunState = privileged.TUNInfo{Gen: 3, Phase: privileged.PhaseActive}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if svc.retries != 1 || m.tunBlocked() || m.tunBusy || m.tunGen != 3 {
		t.Errorf("after a retry: retries %d, blocked %v, gen %d", svc.retries, m.tunBlocked(), m.tunGen)
	}
	if strings.Contains(m.render(), "Traffic is blocked") {
		t.Errorf("the block stayed on screen:\n%s", m.render())
	}
	// r retries too.
	m, _ = phase(m, privileged.PhaseBlocked, 4)
	if _, cmd := press(m, "r"); cmd == nil {
		t.Error("r did not retry")
	}
}

// A retry the capture refused says why, sanitised, and the block stays; the
// state read after it is what says the phase.
func TestRetryFailureSaysWhy(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	svc.retryErr = errors.New("capture core exited\x1b[31m: utun gone")
	svc.tunState = privileged.TUNInfo{Gen: 3, Phase: privileged.PhaseBlocked}
	m, cmd := press(m, "enter")
	next, _ := m.Update(cmd())
	m = next.(Model)
	frame := m.render()
	if !m.tunBlocked() || !strings.Contains(frame, "capture core exited") || strings.Contains(frame, "\x1b") {
		t.Errorf("a failed retry:\n%q", frame)
	}
	// A state read that fails keeps what the model had.
	svc.tunErr = errors.New("broker gone")
	m, cmd = press(m, "enter")
	next, _ = m.Update(cmd())
	if m = next.(Model); m.tunGen != 3 || !m.tunBlocked() {
		t.Errorf("a failed state read moved the phase: gen %d", m.tunGen)
	}
}

// A restore that could not finish has its own state: the filter is still up,
// and `noctis recover` is the way to try again.
func TestRestoreFailedIsVisible(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	svc.restoreErr = fmt.Errorf("%w: the anchor would not flush", privileged.ErrRestoreFailed)
	svc.tunState = privileged.TUNInfo{Gen: 3, Phase: privileged.PhaseBlocked}
	m, _ = press(m, "R")
	m, cmd := press(m, "y")
	next, _ := m.Update(cmd())
	m = next.(Model)
	frame := m.render()
	for _, want := range []string{"Restore failed - the filter is still up.", "noctis recover", "the anchor would not flush"} {
		if !strings.Contains(frame, want) {
			t.Errorf("restore-failed frame lacks %q:\n%s", want, frame)
		}
	}
	if !m.tunRestoreFailed || !m.tunBlocked() {
		t.Error("a failed restore left the block")
	}
	// A retry that brings the capture back clears it.
	svc.tunState = privileged.TUNInfo{Gen: 4, Phase: privileged.PhaseActive}
	m, cmd = press(m, "enter")
	next, _ = m.Update(cmd())
	if m = next.(Model); m.tunRestoreFailed || m.tunBlocked() {
		t.Error("an active capture still reads restore failed")
	}
}

// A broker restarting is a grace window, not an alarm: one calm line, no modal.
func TestRecoveringIsCalm(t *testing.T) {
	m, _ := modeThree(t, plainASCII)
	m, _ = phase(m, privileged.PhaseRecovering, 2)
	if m.tunBlocked() || m.overlayOpen() {
		t.Error("recovering raised the block")
	}
	if got := m.headerStatus(); got != "nl-ams-1 · reconnecting…" {
		t.Errorf("header status = %q", got)
	}
	if got := m.compactStatus(); got != "nl-ams-1 · reconnecting…" {
		t.Errorf("compact status = %q", got)
	}
}

// The watch belongs to the session it was armed for. An answer for another, or
// one that lands after the session ended, is dropped and not re-armed; a failed
// watch waits before it asks again, so a broker that is down is not spun on.
func TestWatchFollowsItsSession(t *testing.T) {
	m, svc := modeThree(t, plainASCII)
	next, cmd := m.Update(tunWatchMsg{id: "another", info: privileged.TUNInfo{Gen: 9, Phase: privileged.PhaseBlocked}})
	if cmd != nil || next.(Model).tunBlocked() {
		t.Error("another session's answer was taken")
	}
	old := tunWatchBackoff
	tunWatchBackoff = time.Millisecond
	t.Cleanup(func() { tunWatchBackoff = old })
	next, cmd = m.Update(tunWatchMsg{id: "sess-3", err: errors.New("broker gone")})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("a failed watch was not re-armed")
	}
	if got, ok := cmd().(tunRearmMsg); !ok || got.id != "sess-3" {
		t.Errorf("the back-off answered %#v", got)
	}
	n := len(svc.watched)
	next, cmd = m.Update(tunRearmMsg{id: "sess-3"})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("the re-arm did not watch")
	}
	cmd()
	if len(svc.watched) != n+1 || svc.watched[n] != 1 {
		t.Errorf("re-armed watch since %v", svc.watched)
	}
	if _, cmd := m.Update(tunRearmMsg{id: "gone"}); cmd != nil {
		t.Error("a re-arm for another session watched")
	}
	// The session ends: its state goes with it, and a late answer is dropped.
	next, _ = m.Update(streamClosedMsg{})
	m = next.(Model)
	if m.tunWatchID != "" || m.tunPhase != "" {
		t.Errorf("tun state outlived the session: %q %q", m.tunWatchID, m.tunPhase)
	}
	if _, cmd := m.Update(tunWatchMsg{id: "sess-3", info: privileged.TUNInfo{Phase: privileged.PhaseBlocked}}); cmd != nil {
		t.Error("a late answer re-armed the watch")
	}
	// A mode-0 session arms nothing.
	svc2 := &fakeService{}
	m2 := base(plainASCII, 80, 24).WithService(svc2).WithConfig(noTest)
	plain := newFakeConn("x")
	plain.events <- ConnEvent{Log: "up"}
	_, cmd = m2.Update(connectedMsg{conn: plain})
	if _, ok := cmd().(tea.BatchMsg); ok {
		t.Error("a mode-0 connect armed the watch")
	}
	// With no service the commands are nil.
	var bare Model
	if bare.tunWatchCmd("x", 0) != nil || bare.tunRetryCmd() != nil || bare.tunRestoreCmd(false) != nil {
		t.Error("commands without a service")
	}
}

// The block's frame in the rich chrome: a red-bordered modal with the two
// buttons, the header reading blocked.
func TestBlockedRich(t *testing.T) {
	m, _ := modeThree(t, richDark)
	m, _ = phase(m, privileged.PhaseBlocked, 2)
	frame := xansi.Strip(m.render())
	for _, want := range []string{"Traffic is blocked", "Restore network  R", "Retry  ↵", "traffic blocked"} {
		if !strings.Contains(frame, want) {
			t.Errorf("rich blocked frame lacks %q:\n%s", want, frame)
		}
	}
	m.tunBusy, m.tunRestoreFailed, m.tunDetail = true, true, "detail"
	frame = xansi.Strip(m.render())
	for _, want := range []string{"Restore failed", "detail", "Working"} {
		if !strings.Contains(frame, want) {
			t.Errorf("rich restore-failed frame lacks %q:\n%s", want, frame)
		}
	}
	m, _ = press(m, "R")
	m.tunBusy = false
	m, _ = press(m, "R")
	if !strings.Contains(xansi.Strip(m.render()), "Restoring sends traffic outside the tunnel.") {
		t.Errorf("rich restore confirmation:\n%s", xansi.Strip(m.render()))
	}
	// Recovering is yellow, not red: a wait, not a fault.
	r, _ := modeThree(t, richDark)
	r, _ = phase(r, privileged.PhaseRecovering, 2)
	if c := r.connCard(); c.tone != toneBusy || c.title != "nl-ams-1 · reconnecting…" {
		t.Errorf("recovering card = %+v", c)
	}
}
