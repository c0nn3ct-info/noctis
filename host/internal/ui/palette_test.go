package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func paletteModel() tea.Model {
	return tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20))
}

func TestPaletteOpensAndFilters(t *testing.T) {
	m := paletteModel()
	m, _ = m.Update(keyPress("ctrl+p"))
	if !m.(Model).palette {
		t.Fatal("ctrl+p did not open the palette")
	}
	out := m.(Model).render()
	if !strings.Contains(out, "Commands") || !strings.Contains(out, "Servers") {
		t.Errorf("palette:\n%s", out)
	}
	// Filter to the ping action.
	m = typeKeys(m, "ping")
	entries := m.(Model).paletteFiltered()
	if len(entries) != 1 || entries[0].key != "p" {
		t.Errorf("filter to ping matched %d entries", len(entries))
	}
}

func TestPaletteRunsScreenSwitch(t *testing.T) {
	m := paletteModel()
	m, _ = m.Update(keyPress("ctrl+p"))
	m = typeKeys(m, "Settings")
	m, _ = m.Update(keyPress("enter"))
	if m.(Model).palette {
		t.Error("palette stayed open after running")
	}
	if m.(Model).screen != ScreenSettings {
		t.Errorf("palette did not switch to Settings: %d", m.(Model).screen)
	}
}

func TestPaletteRunsOverlayAction(t *testing.T) {
	m := paletteModel()
	m, _ = m.Update(keyPress("f2")) // F2 also opens
	if !m.(Model).palette {
		t.Fatal("f2 did not open the palette")
	}
	m = typeKeys(m, "show the keys")
	m, _ = m.Update(keyPress("enter"))
	if !m.(Model).showHelp {
		t.Error("running the help action did not open help")
	}
}

func TestPaletteNavigation(t *testing.T) {
	m := paletteModel()
	m, _ = m.Update(keyPress("ctrl+p"))
	// Down to the entry that opens Traffic, then run it.
	at := -1
	for i, e := range m.(Model).paletteFiltered() {
		if e.nameKey == "tui.screen.traffic" {
			at = i
		}
	}
	if at < 2 {
		t.Fatalf("Traffic is entry %d", at)
	}
	for i := 0; i < at; i++ {
		m, _ = m.Update(keyPress("down"))
	}
	m, _ = m.Update(keyPress("enter"))
	if m.(Model).screen != ScreenTraffic {
		t.Errorf("navigation ran the wrong action: screen %d", m.(Model).screen)
	}
}

func TestPaletteClampAndEmpty(t *testing.T) {
	m := paletteModel()
	m, _ = m.Update(keyPress("ctrl+p"))
	// Up at the top stays at the top.
	m, _ = m.Update(keyPress("up"))
	if m.(Model).paletteCursor != 0 {
		t.Errorf("cursor went negative")
	}
	// A query matching nothing shows the empty line and Enter is a no-op close.
	m = typeKeys(m, "zzzzz")
	if !strings.Contains(m.(Model).render(), "No command matches") {
		t.Errorf("no empty line")
	}
	m, cmd := m.Update(keyPress("enter"))
	if m.(Model).palette || cmd != nil {
		t.Error("enter on no match should close with no command")
	}
}

func TestPaletteEscAndBackspace(t *testing.T) {
	m := paletteModel()
	m, _ = m.Update(keyPress("ctrl+p"))
	m = typeKeys(m, "pxx")
	m, _ = m.Update(keyPress("backspace"))
	if m.(Model).paletteInput.value != "px" {
		t.Errorf("backspace: %q", m.(Model).paletteInput.value)
	}
	m, _ = m.Update(keyPress("esc"))
	if m.(Model).palette {
		t.Error("esc did not close the palette")
	}
}

func TestPaletteRunsRename(t *testing.T) {
	// Running the edit action from the palette opens the rename overlay on the
	// focused server.
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(80, 20).WithService(&fakeService{}).WithServers([]app.ServerSummary{
		{ID: "1", Name: "one", Protocol: "vless"},
	}))
	m, _ = m.Update(keyPress("ctrl+p"))
	m = typeKeys(m, "edit")
	m, cmd := m.Update(keyPress("enter"))
	if m.(Model).palette {
		t.Error("palette stayed open after running the command")
	}
	// The command runs the same key, which asks for the server in full.
	if cmd == nil {
		t.Fatal("the palette's edit asked for nothing")
	}
	m, _ = m.Update(runCmd(cmd))
	if !m.(Model).editing || m.(Model).editID != "1" {
		t.Errorf("the palette did not open the editor: %+v", m.(Model).editID)
	}
}

// The palette offers only what its keys mean here. Running an entry presses its
// key, and a key means different things on different screens: `a` adds a server
// on one and creates a profile on another (§5.5).
func TestPaletteIsScopedToTheScreen(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).
		WithSize(90, 24).WithService(&fakeService{}).
		WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}})
	names := func(mm Model) []string {
		out := []string{}
		for _, e := range mm.paletteFiltered() {
			out = append(out, mm.cat.T(e.nameKey))
		}
		return out
	}
	has := func(list []string, want string) bool {
		for _, s := range list {
			if s == want {
				return true
			}
		}
		return false
	}
	onServers := names(m)
	if !has(onServers, "Add a subscription or servers") {
		t.Errorf("the servers screen does not offer its own actions: %v", onServers)
	}
	if has(onServers, "Create a routing profile") {
		t.Errorf("the servers screen offered a routing action: %v", onServers)
	}
	m.screen = ScreenRoutes
	onRoutes := names(m)
	if !has(onRoutes, "Create a routing profile") {
		t.Errorf("the routes screen does not offer its own actions: %v", onRoutes)
	}
	if has(onRoutes, "Add a subscription or servers") {
		t.Errorf("the routes screen offered a servers action: %v", onRoutes)
	}
	// The screen switches and the global actions are offered everywhere.
	for _, s := range []Screen{ScreenServers, ScreenRoutes, ScreenTraffic, ScreenLog, ScreenTunnels, ScreenSettings} {
		m.screen = s
		list := names(m)
		if !has(list, "Show the keys") || !has(list, "Servers") {
			t.Errorf("screen %d is missing the global entries: %v", s, list)
		}
	}
	// No key is offered twice on one screen: two entries with the same key
	// would be two names for one thing.
	for _, s := range []Screen{ScreenServers, ScreenRoutes, ScreenLog} {
		m.screen = s
		seen := map[string]string{}
		for _, e := range m.paletteFiltered() {
			if first, dup := seen[e.key]; dup {
				t.Errorf("screen %d offers %q twice: %q and %q", s, e.key, first, m.cat.T(e.nameKey))
			}
			seen[e.key] = m.cat.T(e.nameKey)
		}
	}
}
