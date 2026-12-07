package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// The context-help overlay (§5.2), written the way aria2t's is: sections with
// upper-case captions, a fixed key column, lowercase descriptions, and a footer
// that says how to leave. It is one temporary layer over the screen; any key
// closes it, and ↑↓ scroll when the reference is taller than the frame — no
// binding is ever clipped off a short window, which is the one thing a help
// screen must not do.

// helpEntry is one key and what it does, the description by catalog key.
type helpEntry struct {
	key     string
	descKey string
}

// he is the help row for a registry action: its label and description (§5.5).
func he(id string) helpEntry {
	a := act(id)
	return helpEntry{a.label, a.titleKey}
}

// navMove and navJump are the navigation rows; navigation is not a discrete
// registry action, so its help is described here.
var (
	navMove = helpEntry{"↑↓ / jk", "tui.help.move"}
	navJump = helpEntry{"home/end", "tui.help.jump"}
)

// globalHelp is the keys that work on every screen: the screen switch (not a
// single registry action), then the global actions from the registry.
var globalHelp = []helpEntry{
	{"1-6", "tui.help.screens"},
	he("ui.palette"), he("ui.help"), he("ui.quit"), he("ui.cancel"),
}

// screenHelp is the keys specific to a screen, drawn from the registry so the
// help and the keyboard cannot drift.
func screenHelp(s Screen) []helpEntry {
	switch s {
	case ScreenRoutes:
		return []helpEntry{navMove,
			he("profile.select"), he("profile.create"), he("profile.edit"),
			he("profile.fork"), he("profile.remove"), he("profile.export"),
			he("profile.import"), he("server.details"),
			he("routing.global"), he("routing.rules"), he("routing.direct")}
	case ScreenLog:
		return []helpEntry{navMove, he("log.toggleFollow"), he("log.filterLevel"), he("log.export")}
	case ScreenTunnels:
		return []helpEntry{navMove, he("server.details"), he("session.stop")}
	case ScreenSettings:
		return []helpEntry{navMove, he("setting.field"), he("setting.edit"),
			he("setting.toggle"), he("setting.save")}
	case ScreenServers:
		return []helpEntry{
			navMove, navJump,
			he("server.connect"), he("servers.pane"), he("session.setMode"),
			he("session.disconnect"), he("server.details"), he("server.add"),
			he("server.edit"), he("server.ping"), he("subscription.refresh"),
			he("server.copyUri"), he("server.remove"), he("ui.undo"), he("ui.filter"),
		}
	}
	return nil
}

// helpKeyW is the key column; every description starts at the same place.
const helpKeyW = 14

// helpRowCount is how many reference lines the overlay can show at once. The
// flat path spends three rows on the title, its blank line and the footer; the
// rich modal spends five more on its border, padding and the blank line above
// the footer. Getting this wrong is what clipped the last bindings off the
// bottom of a short window.
func (m Model) helpRowCount() int {
	n := m.height - 3
	if m.rich {
		n = m.height - 8
	}
	if n < 3 {
		return 3
	}
	return n
}

// helpKey drives the overlay: ↑↓ scroll, any other key closes. The footer says
// so, and a help screen that swallowed keys silently would be the worst place
// to do it.
func (m Model) helpKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "up", "k":
		m.helpTop--
	case "down", "j":
		m.helpTop++
	default:
		m.showHelp, m.helpTop = false, 0
		return m, nil
	}
	m.clampHelpTop()
	return m, nil
}

// clampHelpTop keeps the scroll inside the reference.
func (m *Model) clampHelpTop() {
	m.helpTop = clamp(m.helpTop, 0, maxInt(0, len(m.helpRows())-m.helpRowCount()))
}

// helpRows is the whole reference as plain lines: this screen's keys first —
// they are why the reader opened it — then the ones that work everywhere.
func (m Model) helpRows() []string {
	var out []string
	if sh := screenHelp(m.screen); len(sh) > 0 {
		out = append(out, m.helpSection(m.cat.T(screenKey(m.screen)), sh, nil)...)
		out = append(out, "")
	}
	return append(out, m.helpSection(m.cat.T("tui.help.everywhere"), globalHelp, nil)...)
}

// helpSection is one captioned block. style, when given, paints the caption and
// the key column for the rich renderer; the flat path passes nil and gets the
// same words with no styling.
func (m Model) helpSection(caption string, entries []helpEntry, style *richStyles) []string {
	head := strings.ToUpper(caption)
	if style != nil {
		head = style.dim.Render(head)
	}
	out := make([]string, 0, len(entries)+1)
	out = append(out, head)
	for _, e := range entries {
		key, desc := padCol(e.key, helpKeyW, false), m.cat.T(e.descKey)
		if style != nil {
			key, desc = style.key.Render(key), style.text.Render(desc)
		}
		out = append(out, "  "+key+desc)
	}
	return out
}

// helpWindow is the visible slice of the reference and the footer that goes
// with it: a scrolling reference says so, a whole one just says how to close.
func (m Model) helpWindow(rows []string) ([]string, string) {
	avail := m.helpRowCount()
	if len(rows) <= avail {
		return rows, m.cat.T("tui.help.close")
	}
	top := clamp(m.helpTop, 0, len(rows)-avail)
	return rows[top : top+avail], m.cat.T("tui.help.scroll")
}

// renderHelp draws the overlay for the flat path: a title, the reference, and
// the close hint on the last line.
func (m Model) renderHelp() string {
	rows, footer := m.helpWindow(m.helpRows())
	lines := []string{" " + m.cat.T("tui.help.title"), ""}
	for _, r := range rows {
		lines = append(lines, " "+r)
	}
	body := fit(lines, m.height-1, m.width)
	return strings.Join(append(body, m.pad(" "+footer)), "\n")
}

// helpContentRich is the same reference for the rich modal, styled.
func (m Model) helpContentRich() []string {
	rs := m.rs
	var all []string
	if sh := screenHelp(m.screen); len(sh) > 0 {
		all = append(all, m.helpSection(m.cat.T(screenKey(m.screen)), sh, &rs)...)
		all = append(all, "")
	}
	all = append(all, m.helpSection(m.cat.T("tui.help.everywhere"), globalHelp, &rs)...)
	rows, footer := m.helpWindow(all)
	out := []string{rs.title.Render(m.cat.T("tui.help.title")), ""}
	out = append(out, rows...)
	return append(out, "", rs.dim.Render(footer))
}
