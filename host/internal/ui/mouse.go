package ui

import (
	tea "charm.land/bubbletea/v2"

	"noctis/internal/present"
)

// Mouse is an accelerator, never the only way to do anything (§5.4): a click
// selects a row, switches a tab, or presses a footer hint; the wheel scrolls the
// list. Everything it does, a key does too. It is off unless the profile enables
// it (View sets the tracking mode), so these handlers only run when it is on.

// overlayOpen reports whether a temporary layer is up; while one is, the mouse
// yields to the keyboard (only the overlay is interactive).
func (m Model) overlayOpen() bool {
	return m.editing || m.adding || m.renaming || m.ruleForm.open || m.picking || m.palette || m.showHelp || m.showDetail ||
		m.confirm != confirmNone || m.tunModal()
}

// mouseClick routes a left click to the tab strip, the card's button, the keybar,
// or a list row.
func (m Model) mouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft {
		return m, nil
	}
	if m.overlayOpen() {
		return m.overlayClick(msg.X, msg.Y)
	}
	m.flash, m.flashErr = "", false // a click clears the one-shot copy flash
	x, y := msg.X, msg.Y
	// The tab strip: its own row on the rich path, the end of the header on the
	// flat one.
	tabRow := 0
	if m.rich {
		tabRow = 1
	}
	if y == tabRow {
		if s, ok := m.tabAt(x); ok {
			return m.openScreen(s)
		}
		return m, nil
	}
	// The connection card's button presses its own key.
	if b, ok := m.cardButtonAt(x, y); ok {
		if k, ok := keyFromToken(b.token); ok {
			return m.key(k)
		}
		return m, nil
	}
	// The keybar (last row): a click on a hint presses its key, unless a filter
	// query has taken the line.
	if y == m.keybarRow() && !m.filtering {
		if k, ok := m.footerKeyAt(x); ok {
			return m.key(k)
		}
		return m, nil
	}
	// The servers screen is two panes: a click picks a subscription or a server,
	// and focuses the pane it landed in.
	if m.screen == ScreenServers {
		return m.serversMouseClick(x, y), nil
	}
	// A list row: move the cursor to it.
	if hasCursor(m.screen) {
		if row, ok := m.rowAt(y); ok {
			m.cursor = row
			m.clampCursor()
		}
	}
	return m, nil
}

// overlayClick is a click while a temporary layer is up. A button presses its
// own key, so clicking one runs exactly the path the keyboard runs; a click
// anywhere on a layer that only reads closes it, which is what its footer
// promises. A click elsewhere on a layer that asks something is ignored:
// dismissing a question by missing it is not an answer.
func (m Model) overlayClick(x, y int) (tea.Model, tea.Cmd) {
	if b, ok := m.buttonAt(x, y); ok {
		if k, ok := keyFromToken(b.token); ok {
			return m.key(k)
		}
		return m, nil
	}
	if m.showHelp || m.showDetail {
		return m.key(tea.KeyPressMsg{Code: tea.KeyEscape})
	}
	return m, nil
}

// serversMouseClick routes a click on the servers screen to the pane it lands
// in: the left column picks a subscription, the rest a server.
func (m Model) serversMouseClick(x, y int) Model {
	subs := m.subscriptions()
	if len(subs) == 0 {
		return m
	}
	contentW := m.serversWide()
	subsW := m.subsPaneWidth(subs, contentW)
	split := contentW >= subsW+3+minServerTable
	cx := x
	if m.rich {
		cx-- // the work area's margin
	}
	wi := y - m.dataTop()
	if split && cx >= 0 && cx < subsW {
		// The left pane starts a row higher: it has no line about its group.
		start, end := windowAround(m.subCursor, len(subs), m.visibleRows()+1)
		if idx := start + wi + 1; wi >= -1 && idx < end {
			m.subCursor, m.pane, m.cursor, m.top = idx, paneSubs, 0, 0
			m.clampSubCursor()
		}
		return m
	}
	if wi < 0 || wi >= m.visibleRows() {
		return m
	}
	if row := m.top + wi; row >= 0 && row < len(m.subServers()) {
		m.cursor, m.pane = row, paneServers
		m.clampCursor()
	}
	return m
}

// mouseWheel scrolls the focused list by a few rows.
func (m Model) mouseWheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	if m.overlayOpen() {
		return m, nil
	}
	const step = 3
	// The Log screen has no cursor; the wheel moves the view, and moving it back
	// releases the follow exactly as the keys do.
	if m.screen == ScreenLog {
		switch msg.Button {
		case tea.MouseWheelUp:
			m.logTop, m.logFollow = m.logStart()-step, false
		case tea.MouseWheelDown:
			m.logTop, m.logFollow = m.logStart()+step, false
		default:
			return m, nil
		}
		m.clampLogTop()
		return m, nil
	}
	if !hasCursor(m.screen) {
		return m, nil
	}
	// On the servers screen the wheel scrolls whichever pane has focus.
	if m.screen == ScreenServers && m.pane == paneSubs {
		switch msg.Button {
		case tea.MouseWheelUp:
			m.subCursor -= step
		case tea.MouseWheelDown:
			m.subCursor += step
		default:
			return m, nil
		}
		m.clampSubCursor()
		m.cursor, m.top = 0, 0
		return m, nil
	}
	switch msg.Button {
	case tea.MouseWheelUp:
		m.cursor -= step
	case tea.MouseWheelDown:
		m.cursor += step
	default:
		return m, nil
	}
	m.clampCursor()
	return m, nil
}

// dataTop is the screen row of the first list row: the work area's top and
// whatever the screen has over its list.
func (m Model) dataTop() int { return m.bodyTop() + m.aboveList() }

// rowAt maps a screen row to a list index, ok only when the click lands on a
// drawn row rather than the blank space below it.
func (m Model) rowAt(y int) (int, bool) {
	wi := y - m.dataTop()
	if wi < 0 || wi >= m.visibleRows() {
		return 0, false
	}
	row := m.top + wi
	if row < 0 || row >= m.rowCount() {
		return 0, false
	}
	return row, true
}

// tabAt maps a click x on the tab strip to a screen.
func (m Model) tabAt(x int) (Screen, bool) {
	for _, s := range m.tabSpans() {
		if x >= s.x && x < s.x+s.w {
			return s.screen, true
		}
	}
	return 0, false
}

// footerKeyAt maps a click x on the keybar to the key of the hint under it. The
// keybar is a leading space, any state text, then the hints two spaces apart, the
// same in the rich and flat layouts (the rich styling is zero-width).
func (m Model) footerKeyAt(x int) (tea.KeyPressMsg, bool) {
	lead, hints, _ := m.footerLayout()
	pos := 1 + present.Width(lead)
	for _, h := range hints {
		w := present.Width(h.text())
		if x >= pos && x < pos+w {
			return keyFromToken(h.key)
		}
		pos += w + 2
	}
	return tea.KeyPressMsg{}, false
}

// keyFromToken turns a keybar token into the key it names, so a click presses
// exactly what the hint says. Unknown or ranged tokens (like "1-6") map to
// nothing.
func keyFromToken(token string) (tea.KeyPressMsg, bool) {
	switch token {
	case "↵", "Enter", "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}, true
	case "esc", "Esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}, true
	case "tab", "Tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}, true
	case "→", "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}, true
	case "space", "Space", " ":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, true
	case "^s":
		return tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}, true
	}
	if r := []rune(token); len(r) == 1 {
		return tea.KeyPressMsg{Code: r[0], Text: token}, true
	}
	return tea.KeyPressMsg{}, false
}
