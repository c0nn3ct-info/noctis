package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/privileged"
)

// ask runs the question the interface puts to the service and takes the answer.
func ask(t *testing.T, m Model) Model {
	t.Helper()
	next, cmd := m.Update(m.heldCmd()())
	if cmd != nil {
		t.Fatalf("the answer started something: %T", cmd())
	}
	return next.(Model)
}

// After a power loss the service blocks everything from boot, for up to a
// minute. The interface opened then has no session and says why nothing works,
// for as long as it lasts, and that it is over once it is.
func TestTheHeldNetworkIsExplained(t *testing.T) {
	svc := &fakeService{tunState: privileged.TUNInfo{Phase: privileged.PhaseRecovering}}
	m := base(plainASCII, 100, 30).WithService(svc)
	m = ask(t, m)
	frame := m.render()
	for _, want := range []string{"The network is held closed", "A whole machine session was cut off", "opens by itself within a minute"} {
		if !strings.Contains(frame, want) {
			t.Errorf("no %q in\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "Not connected") {
		t.Errorf("the card still says only that it is not connected:\n%s", frame)
	}
	if got := m.statusForms(); len(got) != 1 || got[0] != "The network is held closed" {
		t.Errorf("the other screens say %q", got)
	}

	svc.tunState = privileged.TUNInfo{Phase: privileged.PhaseOff}
	m = ask(t, m)
	if m.held != heldNone || m.flash != "The network is open again." || !strings.Contains(m.render(), "Not connected") {
		t.Errorf("after the hold: held %v, said %q", m.held, m.flash)
	}
	// It is said once.
	m.flash = ""
	if m = ask(t, m); m.flash != "" {
		t.Errorf("said again: %q", m.flash)
	}
}

func TestWhatHoldsTheNetwork(t *testing.T) {
	off := privileged.TUNInfo{Phase: privileged.PhaseOff}
	for _, c := range []struct {
		name string
		info privileged.TUNInfo
		err  error
		want heldKind
	}{
		{"off", off, nil, heldNone},
		{"another window's session", privileged.TUNInfo{Phase: privileged.PhaseActive}, nil, heldNone},
		{"the grace window", privileged.TUNInfo{Phase: privileged.PhaseRecovering}, nil, heldGrace},
		{"another window's block", privileged.TUNInfo{Phase: privileged.PhaseBlocked}, nil, heldStuck},
		{"a recovery that has not finished", privileged.TUNInfo{Phase: privileged.PhaseRecovering, Pending: true}, nil, heldStuck},
		{"no service", privileged.TUNInfo{Phase: privileged.PhaseRecovering}, errors.New("no socket"), heldNone},
	} {
		m := ask(t, base(plainASCII, 80, 24).WithService(&fakeService{tunState: c.info, tunErr: c.err}))
		if m.held != c.want || m.flash != "" {
			t.Errorf("%s: held %v, want %v; said %q", c.name, m.held, c.want, m.flash)
		}
	}

	// A session of this interface's has a watch of its own, and the capture it
	// takes over is not a network that opened.
	m, svc := modeThree(t, plainASCII)
	m.held, svc.tunState = heldGrace, privileged.TUNInfo{Phase: privileged.PhaseRecovering}
	if m = ask(t, m); m.held != heldNone {
		t.Errorf("held %v under a live session", m.held)
	}
	m = base(plainASCII, 80, 24).WithService(&fakeService{tunState: off})
	m.held, m.connecting = heldGrace, true
	if m = ask(t, m); m.flash != "" {
		t.Errorf("a connection under way is told %q", m.flash)
	}
}

// It is asked as the interface opens, and again on a tick only while it holds.
func TestTheHeldNetworkIsAskedAbout(t *testing.T) {
	asks := func(cmd tea.Cmd) (n int) {
		if batch, ok := cmd().(tea.BatchMsg); ok {
			n = len(batch)
		}
		return n
	}
	m := base(plainASCII, 80, 24).WithService(&fakeService{})
	m.focused = true
	_, quiet := m.Update(tickMsg{})
	m.held = heldGrace
	_, held := m.Update(tickMsg{})
	if q, h := asks(quiet), asks(held); h != q+1 {
		t.Errorf("a tick asks for %d things, and %d while held", q, h)
	}
}

// Right after a boot the interface can be up before the service is: macOS starts
// both once the network is there. An unanswered question is put again until the
// service answers, so the hold it then sets is explained; with no service at all
// it stops after a minute.
func TestTheHeldNetworkIsAskedAboutUntilTheServiceAnswers(t *testing.T) {
	svc := &fakeService{tunErr: errors.New("no socket")}
	m := base(plainASCII, 80, 24).WithService(svc)
	if m.asksHeld() {
		t.Fatal("asked on a tick before the first answer is in")
	}
	m = ask(t, m)
	if m.held != heldNone || !m.asksHeld() {
		t.Fatalf("held %v, asked again: %v", m.held, m.asksHeld())
	}
	svc.tunErr, svc.tunState = nil, privileged.TUNInfo{Phase: privileged.PhaseRecovering}
	if m = ask(t, m); m.held != heldGrace {
		t.Fatalf("the service is up and holds the network: held %v", m.held)
	}
	// The service restarting under the hold is asked again too.
	svc.tunErr = errors.New("no socket")
	if m = ask(t, m); !m.asksHeld() {
		t.Fatal("the hold was forgotten with one unanswered question")
	}
	svc.tunErr, svc.tunState = nil, privileged.TUNInfo{Phase: privileged.PhaseOff}
	if m = ask(t, m); m.asksHeld() {
		t.Fatal("asked again after the service said the network is open")
	}

	svc.tunErr = errors.New("no socket")
	n := 0
	for m = ask(t, m); m.asksHeld(); m = ask(t, m) {
		if n++; n > 1000 {
			t.Fatal("asked for ever with no service")
		}
	}
	if d := time.Duration(n+1) * reloadInterval; d < 50*time.Second || d > 70*time.Second {
		t.Errorf("gave up after %v, want about a minute", d)
	}
}

// Without a server to connect there is no button, in either wording.
func TestTheHeldCardWithoutAServer(t *testing.T) {
	m := base(plainASCII, 80, 24)
	m.held = heldStuck
	if c := m.connCard(); c.btn == nil || !strings.Contains(c.body[0][0], "not this window's") {
		t.Errorf("card %+v", c)
	}
	m.filter = "no such server"
	if c := m.connCard(); c.btn != nil || c.title != "The network is held closed" {
		t.Errorf("card %+v", c)
	}
}
