package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/i18n"
	"noctis/internal/present"
)

func click(x, y int) tea.MouseClickMsg {
	return tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}
}

// rowOf is the row a text is drawn on, so a click goes where the frame shows it
// rather than where a constant says it should be.
func rowOf(t *testing.T, m Model, text string) int {
	t.Helper()
	for y, ln := range strings.Split(xansi.Strip(m.render()), "\n") {
		if strings.Contains(ln, text) {
			return y
		}
	}
	t.Fatalf("%q is not on the screen:\n%s", text, xansi.Strip(m.render()))
	return 0
}

func mouseServers(prof present.Profile) Model {
	return New(i18n.Default, prof).WithSize(80, 24).WithService(&fakeService{}).
		WithServers([]app.ServerSummary{
			{ID: "1", Name: "one", Protocol: "vless"},
			{ID: "2", Name: "two", Protocol: "vless"},
			{ID: "3", Name: "three", Protocol: "vless"},
		})
}

func TestViewEnablesMouseWhenProfileAllows(t *testing.T) {
	on := New(i18n.Default, present.Profile{Mouse: true}).WithSize(80, 24)
	if on.View().MouseMode != tea.MouseModeCellMotion {
		t.Error("mouse profile did not enable cell-motion tracking")
	}
	off := New(i18n.Default, present.Profile{Mouse: false}).WithSize(80, 24)
	if off.View().MouseMode != tea.MouseModeNone {
		t.Error("mouse-off profile enabled tracking")
	}
}

func TestMouseClickSelectsRowRich(t *testing.T) {
	m := mouseServers(present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark", Mouse: true})
	// x=30 lands in the right (servers) pane, past the subscriptions column.
	mm, _ := m.Update(click(30, rowOf(t, m, "two")))
	if mm.(Model).cursor != 1 || mm.(Model).pane != paneServers {
		t.Errorf("rich row click: cursor %d pane %v, want 1/servers", mm.(Model).cursor, mm.(Model).pane)
	}
}

func TestMouseClickSelectsRowFlat(t *testing.T) {
	m := mouseServers(present.Profile{Plain: true, Glyphs: present.GlyphASCII, Mouse: true})
	mm, _ := m.Update(click(30, rowOf(t, m, "three")))
	if mm.(Model).cursor != 2 || mm.(Model).pane != paneServers {
		t.Errorf("flat row click: cursor %d pane %v, want 2/servers", mm.(Model).cursor, mm.(Model).pane)
	}
}

func TestMouseClickSelectsSubscription(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII, Mouse: true}).
		WithSize(90, 24).WithService(&fakeService{}).WithServers(groupedServers())
	// The left pane lists Alpha, Beta, Manual; x=4 is inside it.
	mm, _ := m.Update(click(4, rowOf(t, m, "Beta")))
	r := mm.(Model)
	if r.pane != paneSubs || r.subCursor != 1 {
		t.Errorf("subscription click: pane %v subCursor %d, want subs/1", r.pane, r.subCursor)
	}
}

func TestMouseClickBlankBelowRows(t *testing.T) {
	m := mouseServers(present.Profile{Plain: true, Glyphs: present.GlyphASCII, Mouse: true})
	before := m.cursor
	mm, _ := m.Update(click(10, 15)) // well below three rows
	if mm.(Model).cursor != before {
		t.Errorf("click on blank space moved the cursor to %d", mm.(Model).cursor)
	}
}

func TestMouseClickTabSwitchesScreenRich(t *testing.T) {
	m := mouseServers(present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark", Mouse: true})
	// The Routes tab is the second chip on the tab strip (y=1); x=15 lands in it.
	mm, _ := m.Update(click(15, 1))
	if mm.(Model).screen != ScreenRoutes {
		t.Errorf("tab click: screen %d, want Routes", mm.(Model).screen)
	}
}

func TestMouseClickFooterPressesKey(t *testing.T) {
	m := mouseServers(present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark", Mouse: true})
	// Find the "a add" hint's x and click it; it should open the add overlay.
	x, ok := footerX(m, "a")
	if !ok {
		t.Fatal("no 'a' hint in the footer")
	}
	mm, _ := m.Update(click(x, 23)) // last row
	if !mm.(Model).adding {
		t.Error("footer click on 'a' did not open add")
	}
}

// footerX returns a column inside the hint whose key is token, mirroring
// footerKeyAt's walk.
func footerX(m Model, token string) (int, bool) {
	lead, hints, _ := m.footerLayout()
	pos := 1 + present.Width(lead)
	for _, h := range hints {
		if h.key == token {
			return pos, true
		}
		pos += present.Width(h.text()) + 2
	}
	return 0, false
}

func TestKeyFromToken(t *testing.T) {
	for _, tok := range []string{"Enter", "↵", "Esc", "Space", "space", "a", "/"} {
		if _, ok := keyFromToken(tok); !ok {
			t.Errorf("keyFromToken(%q) did not resolve", tok)
		}
	}
	if _, ok := keyFromToken("1-6"); ok {
		t.Error("keyFromToken mapped a ranged token")
	}
}

func TestRowAtBounds(t *testing.T) {
	m := screenModel(ScreenRoutes).WithProfiles([]app.ProfileSummary{{Name: "a"}, {Name: "b"}})
	if _, ok := m.rowAt(0); ok { // above the first data row
		t.Error("rowAt mapped a row above the data area")
	}
	if r, ok := m.rowAt(m.dataTop()); !ok || r != 0 {
		t.Errorf("rowAt(dataTop) = %d,%v, want 0,true", r, ok)
	}
	if _, ok := m.rowAt(1000); ok { // far below the list
		t.Error("rowAt mapped a row far below the list")
	}
}

func TestMouseWheelScrolls(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII, Mouse: true}).
		WithSize(60, 14).WithServers(manyServers(50))
	down := tea.MouseWheelMsg{Button: tea.MouseWheelDown}
	mm, _ := m.Update(down)
	if mm.(Model).cursor != 3 {
		t.Errorf("wheel down: cursor %d, want 3", mm.(Model).cursor)
	}
	up := tea.MouseWheelMsg{Button: tea.MouseWheelUp}
	mm, _ = mm.Update(up)
	if mm.(Model).cursor != 0 {
		t.Errorf("wheel up: cursor %d, want 0", mm.(Model).cursor)
	}
}

func TestMouseIgnoredWhileOverlayOpen(t *testing.T) {
	m := mouseServers(present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark", Mouse: true})
	m.showHelp = true
	before := m.cursor
	// A click on a layer that only reads closes it, and reaches nothing behind.
	mm, _ := m.Update(click(10, 5))
	if mm.(Model).cursor != before {
		t.Error("a click acted on the screen behind an overlay")
	}
	if mm.(Model).showHelp {
		t.Error("a click did not close the help")
	}
	// The wheel does nothing at all while a layer is up.
	held := m
	held.confirm, held.confirmName = confirmRemove, "one"
	next, _ := tea.Model(held).Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if next.(Model).cursor != before {
		t.Error("the wheel acted while an overlay was open")
	}
}

func TestMouseRightButtonIgnored(t *testing.T) {
	m := mouseServers(present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark", Mouse: true})
	before := m.cursor
	mm, _ := m.Update(tea.MouseClickMsg{X: 10, Y: 5, Button: tea.MouseRight})
	if mm.(Model).cursor != before {
		t.Error("a right click moved the cursor")
	}
}
