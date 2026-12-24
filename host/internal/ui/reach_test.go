package ui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

// reachModel is the servers screen with one server and a service.
func reachModel(svc Service) Model {
	return New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 24).
		WithService(svc).WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}})
}

// m opens a list rather than stepping to the next reach: two of the three rewrite
// settings of the whole machine, and the list says what each one does before
// anything is chosen.
func TestReachIsChosenFromAList(t *testing.T) {
	m := tea.Model(reachModel(&fakeService{}))
	m, _ = m.Update(keyPress("m"))
	mm := m.(Model)
	if !mm.picking || mm.pickCursor != 0 || mm.mode != 0 {
		t.Fatalf("m: picking=%v cursor=%d mode=%d", mm.picking, mm.pickCursor, mm.mode)
	}
	out := strings.Join(strings.Fields(mm.render()), " ")
	for _, want := range []string{"What goes through the server", "Local proxy in use", "System proxy", "Whole machine",
		"The previous ones come back when you disconnect."} {
		if !strings.Contains(out, want) {
			t.Errorf("the list does not say %q:\n%s", want, mm.render())
		}
	}
	// Enter by reflex keeps what is in use.
	same, cmd := m.Update(keyPress("enter"))
	if s := same.(Model); s.picking || s.mode != 0 || s.flash != "" || cmd != nil {
		t.Errorf("Enter on the reach in use did something: %+v", s.flash)
	}
	// The next one takes it, and says what it covers.
	m, _ = m.Update(keyPress("down"))
	m, _ = m.Update(keyPress("enter"))
	if mm = m.(Model); mm.mode != 2 || !strings.Contains(mm.flash, "programs that follow the system settings") {
		t.Errorf("mode=%d flash=%q", mm.mode, mm.flash)
	}
	if !strings.Contains(mm.render(), "System proxy: programs that follow the system settings") {
		t.Errorf("the card does not say the new reach:\n%s", mm.render())
	}
	// It opens on the one in use, and Esc leaves it.
	m, _ = m.Update(keyPress("m"))
	if m.(Model).pickCursor != 1 {
		t.Errorf("opened on row %d", m.(Model).pickCursor)
	}
	m, _ = m.Update(keyPress("up"))
	m, _ = m.Update(keyPress("esc"))
	if mm = m.(Model); mm.picking || mm.mode != 2 {
		t.Errorf("esc: picking=%v mode=%d", mm.picking, mm.mode)
	}
}

// A reach that cannot be had stays in the list with the reason under it, and
// choosing it neither takes nor closes the list the reason is on.
func TestReachUnavailableSaysWhy(t *testing.T) {
	m := reachModel(&fakeService{}).WithTUN(false, "no broker\x1b[31m here")
	m.picking, m.pickCursor = true, 2
	if out := m.render(); !strings.Contains(out, "Not available: no broker here") || strings.Contains(out, "\x1b") {
		t.Errorf("reason:\n%s", out)
	}
	next, _ := m.reachKey(keyPress("enter"))
	if mm := next.(Model); !mm.picking || mm.mode != 0 {
		t.Errorf("an unavailable reach was taken: picking=%v mode=%d", mm.picking, mm.mode)
	}
	m.tunReason = ""
	if !strings.Contains(m.render(), "Not available: this system does not offer it") {
		t.Errorf("no reason given:\n%s", m.render())
	}
	// The answer to the question the list asks as it opens puts it right.
	got, _ := tea.Model(m).Update(tunSupportMsg{ok: true})
	next, _ = got.(Model).reachKey(keyPress("space"))
	if mm := next.(Model); mm.mode != 3 {
		t.Errorf("mode=%d after the component answered", mm.mode)
	}
}

func TestReachCursorWrapsAndIgnoresOtherKeys(t *testing.T) {
	m := reachModel(&fakeService{})
	m.picking = true
	for _, step := range []struct {
		key  string
		want int
	}{{"up", 2}, {"down", 0}, {"down", 1}, {"up", 0}, {"tab", 0}, {"z", 0}} {
		next, _ := m.reachKey(keyPress(step.key))
		if m = next.(Model); m.pickCursor != step.want {
			t.Fatalf("%s: cursor %d, want %d", step.key, m.pickCursor, step.want)
		}
	}
}

func TestModeSeed(t *testing.T) {
	base := reachModel(&fakeService{})
	if base.WithMode(2).mode != 2 || base.WithMode(0).mode != 0 {
		t.Error("WithMode did not take 2 or 0")
	}
	if base.WithMode(3).mode != 0 {
		t.Error("a mode-3 default took where it is not on offer")
	}
	if base.WithTUN(true, "").WithMode(3).mode != 3 {
		t.Error("WithMode(3) did not take where it is")
	}
}

func TestConnectUsesTheReach(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := tea.Model(reachModel(svc).WithMode(2))
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd))
	if got := m.(Model).connMeta.Mode; got != 2 {
		t.Errorf("connected in mode %d", got)
	}
	if !strings.Contains(m.(Model).render(), "System proxy: programs that follow the system settings") {
		t.Errorf("the connected card does not say the reach:\n%s", m.(Model).render())
	}
}

// Changing the reach of a live session stops it and connects the same server
// again, so the two never overlap.
func TestReachOnALiveSessionReconnects(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := tea.Model(reachModel(svc))
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd))
	m, _ = m.Update(keyPress("m"))
	if !strings.Contains(m.(Model).render(), "Choosing another one reconnects to one.") {
		t.Errorf("the list does not say it reconnects:\n%s", m.(Model).render())
	}
	m, _ = m.Update(keyPress("down"))
	m, cmd = m.Update(keyPress("enter"))
	if mm := m.(Model); mm.mode != 2 || mm.pendingConnect != "1" || cmd == nil {
		t.Fatalf("no switch queued: mode=%d pending=%q", mm.mode, mm.pendingConnect)
	}
	if !strings.Contains(m.(Model).render(), "Switching to one") {
		t.Errorf("the card does not say it is switching:\n%s", m.(Model).render())
	}
	runCmd(cmd) // the fake's Stop closes its stream
	m, cmd = m.Update(streamClosedMsg{})
	if mm := m.(Model); !mm.connecting || mm.connectID != "1" || cmd == nil {
		t.Errorf("the closed stream did not reconnect: %+v", mm.connecting)
	}
}

// The reach cannot change under a connection that is being made: it was taken as
// the connection started.
func TestReachRefusedWhileConnecting(t *testing.T) {
	m := reachModel(&fakeService{})
	m.connecting, m.connectID = true, "1"
	next, _ := tea.Model(m).Update(keyPress("m"))
	if mm := next.(Model); mm.picking || !strings.Contains(mm.flash, "Esc to cancel") {
		t.Errorf("picking=%v flash=%q", mm.picking, mm.flash)
	}
}

// Another reach answers a failure that was about the reach, and no other kind.
func TestReachClearsAFailureOfItsOwn(t *testing.T) {
	m := reachModel(&fakeService{}).WithMode(2)
	m.fail("1", "one", "not here", app.ErrTUNUnavailable)
	next, _ := m.setReach(0)
	if next.(Model).connErr != "" {
		t.Error("the failure of the reach just left is still on the card")
	}
	m.fail("1", "one", "the core exited", errAdd)
	next, _ = m.setReach(0)
	if next.(Model).connErr == "" {
		t.Error("a failure that is not about the reach was dropped")
	}
}

func TestReachListIsTheSameInBothRenderers(t *testing.T) {
	flat := reachModel(&fakeService{})
	rich := New(i18n.Default, richProfile()).WithSize(80, 24).WithService(&fakeService{}).
		WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}})
	flat.picking, rich.picking = true, true
	for _, want := range []string{"Local proxy", "System proxy", "Whole machine", "Choose", "Cancel"} {
		if !strings.Contains(flat.render(), want) || !strings.Contains(xansi.Strip(rich.render()), want) {
			t.Errorf("%q is not in both", want)
		}
	}
}

// The first connection there has ever been asks what is to go through it: the
// default sends one app, and a reader who was not told looks for it in a browser.
func TestFirstConnectionAsksTheReach(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := reachModel(svc).WithFirstConnection(true)
	ask := rulePress(t, m, "enter")
	if !ask.picking || ask.connecting || ask.pickCursor != 0 {
		t.Fatalf("picking=%v connecting=%v cursor=%d", ask.picking, ask.connecting, ask.pickCursor)
	}
	if out := ask.render(); !strings.Contains(out, "Choose what is to go through one;") || !strings.Contains(out, "[Connect  Enter]") ||
		strings.Contains(out, "in use") {
		t.Errorf("the question:\n%s", out)
	}
	// Enter again is the default, and Escape is no connection at all.
	next, cmd := ask.Update(keyPress("enter"))
	if got := next.(Model); !got.connecting || got.connectID != "1" || got.mode != 0 || cmd == nil {
		t.Errorf("Enter twice: connecting=%v to %q in mode %d", got.connecting, got.connectID, got.mode)
	}
	if got := rulePress(t, ask, "esc"); got.connecting || got.picking || !got.firstTime {
		t.Errorf("Escape: connecting=%v picking=%v", got.connecting, got.picking)
	}
	// It is asked once, and not of a reader who has chosen already.
	if got := rulePress(t, ask, "esc", "m", "down", "enter", "enter"); got.picking || !got.connecting || got.mode != 2 {
		t.Errorf("chosen by m: picking=%v connecting=%v mode=%d", got.picking, got.connecting, got.mode)
	}
	if got := m.saved([][2]string{{"defaultMode", "0"}}); got.firstTime {
		t.Error("asked after the setting was made")
	}
}

// Tab keeps the choice for the next start; without it nothing is stored.
func TestReachIsKeptOnRequest(t *testing.T) {
	config := []app.ConfigEntry{{Group: "connection", Name: "defaultMode", Value: "0"}}
	open := func(svc *fakeService, keys ...string) (Model, tea.Cmd) {
		next, _ := reachModel(svc).WithConfig(config).WithTUN(false, "no broker").Update(keyPress("m"))
		var cmd tea.Cmd
		for _, k := range keys {
			next, cmd = next.Update(keyPress(k))
		}
		return next.(Model), cmd
	}
	svc := &fakeService{}
	m, cmd := open(svc, "down", "tab")
	if out := m.render(); !strings.Contains(out, "[x] Keep this choice the next time") {
		t.Errorf("the box:\n%s", out)
	}
	m, cmd = open(svc, "down", "tab", "enter")
	next, reload := m.Update(cmd())
	if svc.configSet != [2]string{"defaultMode", "2"} || next.(Model).mode != 2 || reload == nil ||
		!strings.Contains(next.(Model).flash, "noctis will start with System proxy") {
		t.Errorf("stored %v, mode %d, said %q", svc.configSet, next.(Model).mode, next.(Model).flash)
	}
	refused, _ := m.Update(reachKeptMsg{2, errors.New("the library is locked")})
	if got := refused.(Model); !got.flashErr || !strings.Contains(got.flash, "the library is locked") || got.mode != 2 {
		t.Errorf("refused: %q", got.flash)
	}
	// Not ticked, ticked and unticked, the one it starts with, one not on offer.
	for _, keys := range [][]string{{"down", "enter"}, {"down", "tab", "tab", "enter"}, {"tab", "enter"}, {"up", "tab", "enter"}, {"down", "tab", "up", "enter"}} {
		svc = &fakeService{}
		if _, cmd := open(svc, keys...); cmd != nil {
			runCmd(cmd)
		}
		if len(svc.configSaved) != 0 {
			t.Errorf("%v stored %v", keys, svc.configSaved)
		}
	}
	if m, _ := open(&fakeService{}); !strings.Contains(m.render(), "noctis starts with this one.") {
		t.Errorf("the reach it starts with is not named:\n%s", m.render())
	}
	if m, _ := open(&fakeService{}, "up"); strings.Contains(m.render(), "[ ]") {
		t.Error("a reach that is not on offer can be kept")
	}
	if (Model{}).keepReachCmd(2) != nil {
		t.Error("a write with no service")
	}
}
