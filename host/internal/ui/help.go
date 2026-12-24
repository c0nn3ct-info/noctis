package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// The context-help overlay (§5.2), written the way aria2t's is: captioned
// sections, a fixed key column, lowercase descriptions, and a footer that says how
// to leave. It is one temporary layer over the screen; any key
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

// helpGroup is a captioned block of keys.
type helpGroup struct {
	captionKey string
	entries    []helpEntry
}

// sessionHelp is the live session's keys, which work on every screen.
var sessionHelp = helpGroup{"tui.help.g.connection", []helpEntry{
	he("session.disconnect"), he("session.setMode"), he("session.copyAddress"), he("session.check"),
}}

// globalHelp is the keys that work on every screen: the screen switch (not a
// single registry action), then the global actions from the registry.
var globalHelp = helpGroup{"tui.help.everywhere", []helpEntry{
	{"1-6", "tui.help.screens"},
	he("ui.palette"), he("ui.back"), he("ui.help"), he("ui.quit"), he("ui.cancel"),
}}

// screenHelp is the reference for a screen, drawn from the registry so the help
// and the keyboard cannot drift. The keys are grouped by what they are for: a
// reader opens this to find out how to do something, not to read a list of
// letters.
func screenHelp(s Screen) []helpGroup {
	own := func(entries ...helpEntry) helpGroup { return helpGroup{screenKey(s), entries} }
	switch s {
	case ScreenServers:
		return []helpGroup{
			{"tui.help.g.connection", []helpEntry{he("server.connect"), he("session.disconnect"),
				he("session.setMode"), he("session.copyAddress"), he("session.check"), he("server.fastest")}},
			own(he("server.add"), he("ui.filter"), he("servers.sort"), he("server.ping"), he("server.details"),
				he("server.edit"), he("server.remove"), he("ui.undo"), he("server.copyUri")),
			{"tui.subs.title", []helpEntry{he("servers.pane"), he("subscription.refresh")}},
			{"tui.help.g.moving", []helpEntry{navMove, navJump}},
			globalHelp,
		}
	case screenRules:
		return []helpGroup{own(navMove, he("rule.add"), he("rule.move"), he("rule.edit"), he("rule.remove"),
			he("rule.undo"), he("rule.use"), he("rule.copy"), he("rule.back")), sessionHelp, globalHelp}
	case ScreenRoutes:
		return []helpGroup{own(navMove,
			he("profile.select"), he("profile.rules"), he("profile.create"), he("profile.edit"),
			he("profile.fork"), he("profile.remove"), he("profile.export"),
			he("profile.import"), he("server.details")),
			{"tui.help.g.routing", []helpEntry{he("routing.global"), he("routing.rules"), he("routing.direct")}},
			sessionHelp, globalHelp}
	case ScreenLog:
		return []helpGroup{own(navMove, navJump, he("log.toggleFollow"), he("log.filterLevel"), he("log.export")),
			sessionHelp, globalHelp}
	case ScreenTunnels:
		return []helpGroup{own(navMove, he("server.details"), he("session.stop")),
			{"tui.help.g.connection", []helpEntry{he("session.setMode"), he("session.copyAddress"), he("session.check")}}, globalHelp}
	case ScreenSettings:
		return []helpGroup{own(navMove, he("setting.field"), he("setting.edit"),
			he("setting.toggle"), he("setting.save")), sessionHelp, globalHelp}
	}
	return []helpGroup{sessionHelp, globalHelp}
}

// helpKeyW is the key column; every description starts at the same place.
const helpKeyW = 13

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
	switch asCommand(k).String() {
	case "up", "k":
		m.helpTop--
	case "down", "j":
		m.helpTop++
	case "pgup":
		m.helpTop -= m.helpRowCount()
	case "pgdown", " ", "space":
		m.helpTop += m.helpRowCount()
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

// helpWidth is the width the reference is laid out in.
func (m Model) helpWidth() int {
	if m.rich {
		return m.modalWidth()
	}
	return m.width - 2
}

// helpRows is the whole reference as drawn lines: this screen's keys first — they
// are why the reader opened it — then the ones that work everywhere. In two
// columns where they fit, so that on most terminals the reference is one page.
func (m Model) helpRows() []string {
	groups := screenHelp(m.place())
	blocks := make([][]string, 0, len(groups))
	total := 0
	for _, g := range groups {
		b := m.helpSection(g)
		blocks = append(blocks, b)
		total += len(b) + 1
	}
	stack := func(bs [][]string) (out []string, w int) {
		for i, b := range bs {
			if i > 0 {
				out = append(out, "")
			}
			out = append(out, b...)
		}
		for _, ln := range out {
			w = maxInt(w, lipgloss.Width(ln))
		}
		return out, w
	}
	all, _ := stack(blocks)
	if len(all) <= m.helpRowCount() {
		return all
	}
	split, rows := 0, 0
	for split < len(blocks)-1 && rows+len(blocks[split]) <= (total+1)/2+1 {
		rows += len(blocks[split]) + 1
		split++
	}
	left, lw := stack(blocks[:split])
	right, rw := stack(blocks[split:])
	if split == 0 || lw+4+rw > m.helpWidth() {
		return all
	}
	out := make([]string, maxInt(len(left), len(right)))
	for i := range out {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		out[i] = padRich(l, lw+4) + r
	}
	return out
}

// helpSection is one captioned block.
func (m Model) helpSection(g helpGroup) []string {
	out := make([]string, 0, len(g.entries)+1)
	out = append(out, m.paint(toneStrong, m.cat.T(g.captionKey)))
	for _, e := range g.entries {
		out = append(out, "  "+m.paint(toneKey, padCol(m.keyName(e.key), helpKeyW, false))+m.paint(toneText, m.cat.T(e.descKey)))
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
	return rows[top : top+avail], m.keyName(m.cat.T("tui.help.scroll"))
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

// helpContentRich is the same reference for the rich modal.
func (m Model) helpContentRich() []string {
	rows, footer := m.helpWindow(m.helpRows())
	out := []string{m.rs.title.Render(m.cat.T("tui.help.title")), ""}
	out = append(out, rows...)
	return append(out, "", m.rs.dim.Render(footer))
}
