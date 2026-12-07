package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func idleModel(svc Service) tea.Model {
	return tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(80, 24).WithService(svc).
		WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}}))
}

// A window nobody is looking at asks for nothing: no store read, no sample, and
// no next tick (§5.14). Focus resumes exactly one cycle.
func TestBlurStopsThePolling(t *testing.T) {
	m := idleModel(&fakeService{})
	if !m.(Model).focused {
		t.Fatal("the interface did not start focused")
	}
	// Focused, a tick reloads and schedules the next.
	if _, cmd := m.Update(tickMsg{}); cmd == nil {
		t.Fatal("a focused tick did nothing")
	}
	m, _ = m.Update(tea.BlurMsg{})
	if m.(Model).focused {
		t.Fatal("blur did not clear the focus")
	}
	if _, cmd := m.Update(tickMsg{}); cmd != nil {
		t.Error("a blurred tick still asked for something")
	}
	// Focus resumes, once.
	m2, cmd := m.Update(tea.FocusMsg{})
	if !m2.(Model).focused || cmd == nil {
		t.Fatal("focus did not resume the polling")
	}
	// A second focus message changes nothing: the cycle is already running.
	if _, again := m2.Update(tea.FocusMsg{}); again != nil {
		t.Error("a repeated focus started a second poll cycle")
	}
}

// Only one traffic sample is ever outstanding, so a controller that answers
// slowly cannot build a queue behind it.
func TestOneStatsSampleInFlight(t *testing.T) {
	svc := &fakeService{connOut: newFakeConn("one")}
	m := idleModel(svc)
	m, cmd := m.Update(keyPress("enter"))
	m, _ = m.Update(runCmd(cmd)) // connected
	m, _ = m.Update(tickMsg{})
	if !m.(Model).statsInFlight {
		t.Fatal("the first tick did not mark a sample in flight")
	}
	// A tick while one is out asks for no second sample.
	before := m.(Model).statsInFlight
	m2, _ := m.Update(tickMsg{})
	if !before || !m2.(Model).statsInFlight {
		t.Error("a second sample was requested")
	}
	// The answer clears it, and the next tick asks again.
	m3, _ := m.Update(statsMsg{up: 1, down: 2, ok: true})
	if m3.(Model).statsInFlight {
		t.Error("the sample stayed marked in flight")
	}
	m4, _ := m3.Update(tickMsg{})
	if !m4.(Model).statsInFlight {
		t.Error("the next tick did not sample")
	}
	// Blurred, a live session is still not sampled — but nothing about the
	// session itself was paused: its stream is a command of its own.
	blurred, _ := m3.Update(tea.BlurMsg{})
	if next, cmd := blurred.Update(tickMsg{}); cmd != nil || next.(Model).statsInFlight {
		t.Error("a blurred window sampled a live session")
	}
	if blurred.(Model).conn == nil {
		t.Error("blur tore down the session")
	}
}

// The view asks the terminal to report focus; without that none of the above
// ever fires.
func TestViewRequestsFocusReports(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 24)
	if !m.View().ReportFocus {
		t.Error("the view does not ask for focus reports")
	}
}
