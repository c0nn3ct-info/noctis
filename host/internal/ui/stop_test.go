package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/i18n"
	"noctis/internal/present"
)

func tunnelsModel(svc Service) tea.Model {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20).WithService(svc).
		WithSessions([]Session{
			{ID: "s1", Surface: "system", Core: "sing-box", Mode: 2, Lifecycle: "active", Alive: true},
			{ID: "s2", Surface: "run", Core: "xray", Mode: 1, Lifecycle: "idle", Alive: true},
		})
	m.screen = ScreenTunnels
	return tea.Model(m)
}

func TestStopFocusedSession(t *testing.T) {
	svc := &fakeService{}
	m := tunnelsModel(svc)
	m, _ = m.Update(keyPress("down")) // focus s2
	m, cmd := m.Update(keyPress("x"))
	if cmd == nil {
		t.Fatal("x issued no stop command")
	}
	msg := runCmd(cmd)
	if len(svc.stopped) != 1 || svc.stopped[0] != "s2" {
		t.Errorf("stopped %v, want [s2]", svc.stopped)
	}
	// The stop result triggers a reload.
	_, cmd = m.Update(msg)
	if cmd == nil {
		t.Error("stopDone did not schedule a reload")
	}
}

// The browser helper's row is labelled as the helper's and offers no stop: its
// core is the extension's, and it has no mailbox to ask. x says so instead.
func TestStopRefusesTheBrowserHelper(t *testing.T) {
	svc := &fakeService{}
	for _, rich := range []bool{false, true} {
		m := New(i18n.Default, present.Profile{Plain: !rich, Glyphs: present.GlyphASCII}).WithSize(80, 20).WithService(svc).
			WithSessions([]Session{
				{ID: "b1000000", Surface: "browser", Core: "sing-box", Lifecycle: "active", Alive: true},
				{ID: "b2000000", Surface: "browser", Core: "xray", Lifecycle: "active", Alive: false},
			})
		m.screen = ScreenTunnels
		if out := m.render(); !containsAll(out, "browser", "helper", "not running") {
			t.Errorf("rich=%v: the helper's rows:\n%s", rich, out)
		}
		next, cmd := tea.Model(m).Update(keyPress("x"))
		if cmd != nil {
			t.Fatalf("rich=%v: x on the browser helper issued a stop", rich)
		}
		if got := next.(Model).flash; !containsAll(got, "browser helper", "extension") {
			t.Errorf("rich=%v: flash = %q", rich, got)
		}
		if out := next.(Model).render(); !containsAll(out, "extension starts and stops it") {
			t.Errorf("rich=%v: the refusal is not shown:\n%s", rich, out)
		}
	}
	if len(svc.stopped) != 0 {
		t.Errorf("stopped %v", svc.stopped)
	}
	// The details pane names the helper too.
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 30).
		WithSessions([]Session{{ID: "b1000000", Surface: "browser", Core: "sing-box", Lifecycle: "active", Alive: true}})
	m.screen = ScreenTunnels
	next, _ := tea.Model(m).Update(keyPress("o"))
	if out := next.(Model).render(); !containsAll(out, "browser helper") {
		t.Errorf("details:\n%s", out)
	}
}

func TestStopGuards(t *testing.T) {
	svc := &fakeService{}
	// x off the tunnels screen does nothing.
	m := New(i18n.Default, present.Profile{Plain: true}).WithSize(80, 20).WithService(svc)
	if _, cmd := m.Update(keyPress("x")); cmd != nil {
		t.Error("x on servers issued a stop")
	}
	// x on an empty tunnels list does nothing.
	empty := New(i18n.Default, present.Profile{Plain: true}).WithSize(80, 20).WithService(svc)
	empty.screen = ScreenTunnels
	if _, cmd := tea.Model(empty).Update(keyPress("x")); cmd != nil {
		t.Error("x on an empty tunnels list issued a stop")
	}
	// No service: x is a no-op.
	ns := New(i18n.Default, present.Profile{Plain: true}).WithSize(80, 20).WithSessions([]Session{{ID: "s1"}})
	ns.screen = ScreenTunnels
	if _, cmd := tea.Model(ns).Update(keyPress("x")); cmd != nil {
		t.Error("x with no service issued a stop")
	}
}

func TestStopHelpShowsOnTunnels(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20)
	m.screen = ScreenTunnels
	m.showHelp = true
	out := m.render()
	if !containsAll(out, "stop this session", "Tunnels") {
		t.Errorf("tunnels help missing stop:\n%s", out)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !contains(s, sub) {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
