package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func TestModeSelect(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20).
		WithServers([]app.ServerSummary{{ID: "1", Name: "one"}}))
	// Idle status shows the mode; m toggles 0 -> 2 -> 0.
	if !strings.Contains(m.(Model).render(), "mode 0") {
		t.Errorf("idle status missing mode:\n%s", m.(Model).render())
	}
	// Turning the system mode on asks first (§5.8), then takes.
	m, _ = m.Update(keyPress("m"))
	m, _ = m.Update(keyPress("y"))
	if m.(Model).mode != 2 || !strings.Contains(m.(Model).render(), "mode 2") {
		t.Errorf("m did not select mode 2: %d", m.(Model).mode)
	}
	m, _ = m.Update(keyPress("m"))
	if m.(Model).mode != 0 {
		t.Errorf("m did not toggle back to 0: %d", m.(Model).mode)
	}
}

func TestModeSeedAndConnectUsesIt(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	base := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20).
		WithService(svc).WithServers([]app.ServerSummary{{ID: "1", Name: "one"}}).WithMode(2)
	if base.mode != 2 {
		t.Fatalf("WithMode(2) = %d", base.mode)
	}
	// WithMode ignores anything but 2 (0 is the zero value already).
	if New(i18n.Default, present.Profile{}).WithMode(0).mode != 0 {
		t.Error("WithMode(0) changed the mode")
	}
	m := tea.Model(base)
	m, cmd := m.Update(keyPress("enter"))
	msg := runCmd(cmd)
	m, _ = m.Update(msg)
	if m.(Model).connMeta.Mode != 2 {
		t.Errorf("connect did not use mode 2: %d", m.(Model).connMeta.Mode)
	}
	if !strings.Contains(m.(Model).render(), "mode 2") {
		t.Errorf("connected status missing mode 2:\n%s", m.(Model).render())
	}
}

func TestModeSwitchWhileConnectedReconnects(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20).
		WithService(svc).WithServers([]app.ServerSummary{{ID: "1", Name: "one"}}))
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd)) // connected, mode 0
	// m while connected: asks, then switches the mode and stops the session to
	// reconnect.
	m, _ = m.Update(keyPress("m"))
	m, cmd = m.Update(keyPress("y"))
	if m.(Model).mode != 2 || m.(Model).pendingConnect != "1" {
		t.Fatalf("m did not queue a mode switch: mode=%d pending=%q", m.(Model).mode, m.(Model).pendingConnect)
	}
	if cmd == nil {
		t.Fatal("m while connected issued no disconnect")
	}
	runCmd(cmd) // conn.Stop closes the fake stream
	// The stream close triggers the reconnect in the new mode.
	next, cmd2 := m.Update(streamClosedMsg{})
	if !next.(Model).connecting || next.(Model).connectID != "1" || cmd2 == nil {
		t.Errorf("stream close did not reconnect: %+v", next.(Model))
	}
}

func TestLogWaitingWhenConnected(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20).
		WithService(svc).WithServers([]app.ServerSummary{{ID: "1", Name: "one"}}))
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd)) // connected, no log yet
	mm := m.(Model)
	mm.screen = ScreenLog
	if !strings.Contains(mm.render(), "Waiting for the core") {
		t.Errorf("log screen should say waiting, not no-session:\n%s", mm.render())
	}
}

func TestModeCycleGatesTUN(t *testing.T) {
	base := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20).
		WithServers([]app.ServerSummary{{ID: "1", Name: "one"}})
	// Without TUN support the cycle is 0 <-> 2 and never reaches 3.
	if got := base.availableModes(); len(got) != 2 {
		t.Errorf("modes without tun = %v", got)
	}
	if base.WithMode(3).mode != 0 {
		t.Error("a mode-3 default took without TUN support")
	}
	// With TUN support mode 3 joins the cycle, and WithMode(3) takes.
	sup := base.WithTUN(true)
	if got := sup.availableModes(); len(got) != 3 || got[2] != 3 {
		t.Errorf("modes with tun = %v", got)
	}
	if sup.WithMode(3).mode != 3 {
		t.Error("WithMode(3) did not take with TUN support")
	}
	// From mode 2, m advances to 3 through the confirmation, which names TUN.
	sup.mode = 2
	mm, _ := sup.toggleMode()
	r := mm.(Model)
	if r.confirm != confirmSystemMode || r.pendingSystemMode != 3 {
		t.Fatalf("toggle to 3 did not confirm: confirm=%v pending=%d", r.confirm, r.pendingSystemMode)
	}
	if !strings.Contains(r.confirmQuestion(), "TUN") {
		t.Errorf("mode-3 confirm is not the TUN wording: %q", r.confirmQuestion())
	}
	applied, _ := r.applySystemMode()
	if applied.(Model).mode != 3 {
		t.Errorf("applying mode 3 = %d", applied.(Model).mode)
	}
	if applied.(Model).nextMode() != 0 {
		t.Errorf("nextMode from 3 = %d, want 0", applied.(Model).nextMode())
	}
	// A confirmation with no pending mode still turns a system mode on.
	base.pendingSystemMode = 0
	if ap, _ := base.applySystemMode(); ap.(Model).mode != 2 {
		t.Errorf("applySystemMode with no pending = %d, want 2", ap.(Model).mode)
	}
}
