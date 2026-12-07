package ui

import (
	"strings"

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
	return m.editing || m.adding || m.renaming || m.palette || m.showHelp || m.showDetail || m.confirm != confirmNone ||
		m.tunModal()
}

// mouseClick routes a left click to the tab strip, the keybar, or a list row.
func (m Model) mouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft {
		return m, nil
	}
	if m.overlayOpen() {
		return m.overlayClick(msg.X, msg.Y)
	}
	m.flash, m.flashErr = "", false // a click clears the one-shot copy flash
	x, y := msg.X, msg.Y
	// The rich tab strip: click a tab to switch screens.
	if m.rich && y == 1 {
		if s, ok := m.tabAt(x); ok && s != m.screen {
			m.saveCursor()
			m.screen = s
			m.restoreCursor()
			m.clampCursor()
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
		cx -= 2 // the panel border and left padding
	}
	wi := y - m.dataTop()
	if wi < 0 {
		return m
	}
	if split && cx >= 0 && cx < subsW {
		start, _ := windowAround(m.subCursor, len(subs), m.visibleRows())
		if idx := start + wi; idx >= 0 && idx < len(subs) {
			m.subCursor, m.pane, m.cursor, m.top = idx, paneSubs, 0, 0
			m.clampSubCursor()
		}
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

// dataTop is the screen row of the first list row: below the header, tab strip
// and panel border (rich), or below the header, rule and column header (flat).
func (m Model) dataTop() int {
	if m.rich {
		return 4
	}
	return 3
}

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

// tabAt maps a click x on the rich tab strip to a screen. The x walk mirrors
// richTabs exactly: a leading space, then each tab (a badge padded by one on
// each side, or a "[ label ]" chip) separated by a space.
func (m Model) tabAt(x int) (Screen, bool) {
	pos := 1 // the leading space
	for s := ScreenServers; s <= screenCount; s++ {
		label := numLabel(int(s)) + " " + m.cat.T(screenKey(s))
		w := len(label) + 4 // "[ label ]"
		if s == m.screen {
			w = len(label) + 2 // badge padding
		}
		if x >= pos && x < pos+w {
			return s, true
		}
		pos += w + 1 // the join space
	}
	return 0, false
}

// footerKeyAt maps a click x on the keybar to the key of the hint under it. The
// keybar is a leading space then "key label" fields separated by two spaces, the
// same in the rich and flat layouts (the rich styling is zero-width).
func (m Model) footerKeyAt(x int) (tea.KeyPressMsg, bool) {
	lead, fields, _ := m.footerLayout()
	pos := 1 + present.Width(lead) // the leading space, then any state text
	for _, f := range fields {
		w := present.Width(f)
		if x >= pos && x < pos+w {
			token, _, _ := strings.Cut(f, " ")
			return keyFromToken(token)
		}
		pos += w + 2 // the two-space separator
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
	case "space", "Space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, true
	case "^s":
		return tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}, true
	}
	if r := []rune(token); len(r) == 1 {
		return tea.KeyPressMsg{Code: r[0], Text: token}, true
	}
	return tea.KeyPressMsg{}, false
}
