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

func TestPaletteNavigateEmpty(t *testing.T) {
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20))
	m, _ = m.Update(keyPress("ctrl+p"))
	m = typeKeys(m, "zzzz") // no match
	// Down/up on an empty result keep the cursor at zero, no panic.
	m, _ = m.Update(keyPress("down"))
	m, _ = m.Update(keyPress("up"))
	if m.(Model).paletteCursor != 0 {
		t.Errorf("cursor moved on empty palette: %d", m.(Model).paletteCursor)
	}
}

func TestConnectFocusedGuardEmpty(t *testing.T) {
	svc := &fakeService{}
	m := tea.Model(New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 20).
		WithService(svc).WithServers([]app.ServerSummary{{ID: "1", Name: "keep"}}))
	m, _ = m.Update(keyPress("/"))
	m = typeKeys(m, "zzz")             // filter matches nothing -> cursor past the list
	m, _ = m.Update(keyPress("enter")) // in filter mode: keeps filter, leaves typing
	if _, cmd := m.Update(keyPress("enter")); cmd != nil {
		t.Error("enter connected with no focused server")
	}
}

func TestStyleCursorRowOffWindow(t *testing.T) {
	// A cursor scrolled far with a header-only fitted block: the guard holds.
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 12).
		WithServers(manyServers(40))
	m.cursor = 39
	m.top = 39
	lines := m.styleCursorRow([]string{"only-header"})
	if len(lines) != 1 {
		t.Errorf("guard changed the slice length")
	}
}

func TestVisibleRowsTiny(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true}).WithSize(80, 3)
	if m.visibleRows() != 0 {
		t.Errorf("visibleRows at height 3 = %d, want 0", m.visibleRows())
	}
}

func TestRunConfirmedNoneIsNoop(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true})
	m.confirm = confirmNone
	next, cmd := m.runConfirmed()
	if cmd != nil || next.(Model).confirm != confirmNone {
		t.Error("runConfirmed with no pending action should be a no-op")
	}
}

// Every command builder is a no-op without a service or without a target, so a
// key pressed before the first load cannot produce a command with nothing
// behind it.
func TestCommandBuildersAreGuarded(t *testing.T) {
	bare := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 24)
	cases := map[string]tea.Cmd{
		"copy":        bare.copyCmd("id"),
		"refresh":     bare.refreshCmd("sub"),
		"refreshAll":  bare.refreshAllCmd(),
		"routing":     bare.setRoutingCmd("rules"),
		"stop":        bare.stopCmd("id"),
		"reload":      bare.reloadCmd(),
		"add":         bare.addCmd("vless://x"),
		"remove":      bare.removeCmd([]string{"id"}),
		"ping":        bare.pingCmd([]string{"id"}),
		"export":      bare.exportLogCmd("out.txt"),
		"profDetail":  bare.profileDetailCmd("p1"),
		"profRemove":  bare.removeProfileCmd("p1"),
		"statsNoConn": bare.statsCmd(),
	}
	for name, cmd := range cases {
		if cmd != nil {
			t.Errorf("%s built a command with no service", name)
		}
	}
	// With a service, an empty target is still refused.
	svc := bare.WithService(&fakeService{})
	empty := map[string]tea.Cmd{
		"copy":       svc.copyCmd(""),
		"refresh":    svc.refreshCmd(""),
		"stop":       svc.stopCmd(""),
		"add":        svc.addCmd(""),
		"remove":     svc.removeCmd(nil),
		"ping":       svc.pingCmd(nil),
		"export":     svc.exportLogCmd(""),
		"profDetail": svc.profileDetailCmd(""),
		"profRemove": svc.removeProfileCmd(""),
	}
	for name, cmd := range empty {
		if cmd != nil {
			t.Errorf("%s built a command with an empty target", name)
		}
	}
	// A failed add reports the error rather than a partial list.
	failing := bare.WithService(&fakeService{addErr: errAdd})
	if msg, ok := runCmd(failing.addCmd("vless://x")).(addDoneMsg); !ok || msg.err == nil {
		t.Errorf("a failed add did not report the error: %#v", msg)
	}
}

// The single-field overlay names what it is editing for every kind it has.
func TestRenameKeysCoverEveryKind(t *testing.T) {
	m := New(i18n.Default, present.Profile{Plain: true, Glyphs: present.GlyphASCII}).WithSize(80, 24)
	for _, kind := range []renameKind{renameLogPath, renameProfile, renameNewProfile, renameForkedFrom} {
		m.renameKind = kind
		title, prompt, invalid := m.renameKeys()
		for _, k := range []string{title, prompt, invalid} {
			if got := i18n.Default.T(k); got == "" || got[0] == '[' {
				t.Errorf("kind %d: key %q does not resolve", kind, k)
			}
		}
	}
}

// Mouse and frame edges: a click that lands on nothing, a wheel on a screen with
// no list, a keybar token that names no key, and the tab strip on a frame too
// narrow to hold the status beside it.
func TestMouseAndFrameEdges(t *testing.T) {
	prof := present.Profile{Plain: true, Glyphs: present.GlyphASCII, Mouse: true}
	m := tea.Model(New(i18n.Default, prof).WithSize(80, 24).WithService(&fakeService{}).
		WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}}))
	// A right click does nothing.
	if _, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseRight}); cmd != nil {
		t.Error("a right click acted")
	}
	// A click while an overlay is open is swallowed by the overlay.
	over := m.(Model)
	over.showHelp = true
	if _, cmd := tea.Model(over).Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 1, Y: 1}); cmd != nil {
		t.Error("a click reached the screen behind an overlay")
	}
	// A click above the first row lands on nothing.
	if next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 1, Y: 0}); next.(Model).cursor != 0 {
		t.Error("a click on the header moved the cursor")
	}
	// A wheel on a screen with no list does nothing.
	traffic := m.(Model)
	traffic.screen = ScreenTraffic
	if _, cmd := tea.Model(traffic).Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp}); cmd != nil {
		t.Error("the wheel acted on a screen with no list")
	}
	// A wheel button that is not up or down does nothing, on both paths.
	if _, cmd := m.Update(tea.MouseWheelMsg{Button: tea.MouseLeft}); cmd != nil {
		t.Error("a non-wheel button scrolled")
	}
	subs := m.(Model)
	subs.pane = paneSubs
	if next, _ := tea.Model(subs).Update(tea.MouseWheelMsg{Button: tea.MouseLeft}); next.(Model).subCursor != 0 {
		t.Error("a non-wheel button scrolled the subscriptions")
	}
	// A row index past the list is not a row.
	mm := m.(Model)
	if _, ok := mm.rowAt(200); ok {
		t.Error("a click far below the list found a row")
	}
	// A keybar token that names no key.
	if _, ok := keyFromToken("1-6"); ok {
		t.Error("a range token became a key")
	}
	if k, ok := keyFromToken("tab"); !ok || k.Code != tea.KeyTab {
		t.Error("tab did not map to the tab key")
	}
	// A tab strip wider than the frame keeps the tabs and drops the status.
	narrow := m.(Model)
	narrow.width = minWidth
	line := strings.Split(narrow.render(), "\n")[0]
	if !strings.Contains(line, "Servers") {
		t.Errorf("the tabs were dropped: %q", line)
	}
}

// A rich frame with no room for its content, and a modal wider than the frame,
// still produce a whole frame rather than a panic.
func TestRichFrameExtremes(t *testing.T) {
	prof := present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}
	m := New(i18n.Default, prof).WithSize(minWidth, minHeight).
		WithServers([]app.ServerSummary{{ID: "1", Name: "one", Protocol: "vless"}})
	m.showHelp = true
	lines := strings.Split(m.render(), "\n")
	if len(lines) != minHeight {
		t.Errorf("%d lines, want %d", len(lines), minHeight)
	}
	// The add overlay's error line, and the single-field overlay's.
	add := m
	add.showHelp, add.adding, add.addErr = false, true, true
	if !strings.Contains(xansi.Strip(add.render()), "not a share link") {
		t.Errorf("the add error is not shown:\n%s", xansi.Strip(add.render()))
	}
	ren := m
	ren.showHelp = false
	ren.renaming, ren.renameKind, ren.renameErr = true, renameProfile, true
	if !strings.Contains(xansi.Strip(ren.render()), "not accepted") {
		t.Errorf("the rename error is not shown:\n%s", xansi.Strip(ren.render()))
	}
}
