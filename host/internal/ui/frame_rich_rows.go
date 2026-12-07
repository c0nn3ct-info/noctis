package ui

import (
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"noctis/internal/app"
)

// The rich row builders colour individual cells — a server's state and latency,
// a session's liveness, the traffic speeds — the per-cell fidelity of aria2t's
// rows. Unselected rows carry only foreground colours, so their several spans
// never band; the focused row is a single bright span on the selection
// background, which fills the row cleanly (a multi-span background would drop
// after the first reset).

// richLeft is the styled work-area lines for a screen, padded to exactly h lines
// each w wide. Screens with coloured cells have their own builder; the rest fall
// back to styling the flat body.
func (m Model) richLeft(w, h int) []string {
	var lines []string
	switch m.screen {
	case ScreenTraffic:
		lines = m.richTrafficLines(w)
	case ScreenTunnels:
		lines = m.richTunnelsLines(w)
	case ScreenSettings:
		lines = m.settingsBody(w, h, &m.rs)
	default:
		return m.styleRows(fit(m.screenBody(w, h), h, w), w)
	}
	return padRichLines(lines, w, h)
}

// padRichLines makes lines exactly h entries, each exactly w wide: extra lines
// are dropped, missing ones blank, and a short line is right-padded (ANSI-aware,
// so styled cells count by their glyphs). Padding here rather than trusting the
// builders means a row that a terminal draws a little wide (emoji and flags vary
// by terminal) has slack before the border instead of wrapping.
func padRichLines(lines []string, w, h int) []string {
	out := make([]string, h)
	blank := strings.Repeat(" ", w)
	for i := 0; i < h; i++ {
		if i >= len(lines) {
			out[i] = blank
			continue
		}
		out[i] = lines[i]
		if gap := w - lipgloss.Width(lines[i]); gap > 0 {
			out[i] += strings.Repeat(" ", gap)
		}
	}
	return out
}

// richLatCell colours the latency cell: pending yellow, a measurement green, a
// failure red, and an unmeasured dash faint.
func (m Model) richLatCell(id string, w int) string {
	rs := m.rs
	plain := m.latencyCell(id)
	style := rs.faint
	switch {
	case m.pinging[id]:
		style = rs.yellow
	default:
		if r, ok := m.latency[id]; ok {
			if r.OK {
				style = rs.green
			} else {
				style = rs.red
			}
		}
	}
	return style.Render(padCol(plain, w, true))
}

// richStateCell colours the state cell by state.
func (m Model) richStateCell(s app.ServerSummary, w int) string {
	rs := m.rs
	state := m.serverState(s)
	style := rs.dim
	switch state {
	case "[ACTIVE]":
		style = rs.green
	case "[ WAIT ]":
		style = rs.yellow
	case "[UNSUPP]":
		style = rs.red
	}
	return style.Render(padCol(stateWord(state), w, false))
}

// stateWord is the bracketless state word the rich rows show (aria2t style): the
// colour carries the emphasis, so the brackets the flat path needs are dropped.
func stateWord(state string) string {
	switch state {
	case "[ACTIVE]":
		return "active"
	case "[ WAIT ]":
		return "waiting"
	case "[UNSUPP]":
		return "unsupp"
	}
	return "idle"
}

// richTunnelsLines is the sessions list with a coloured liveness cell.
func (m Model) richTunnelsLines(w int) []string {
	rs := m.rs
	if len(m.sessions) == 0 {
		return m.emptyRich(m.rw()-2, m.emptyTunnels())
	}
	head := rs.dim.Render("  " + padCol(m.colHead("tui.col.session"), 10, false) + "  " + padCol(m.colHead("tui.col.surface"), 8, false) + "  " +
		padCol(m.colHead("tui.col.core"), 9, false) + "  " + padCol(m.colHead("tui.col.mode"), 5, true) + "  " + padCol(m.colHead("tui.col.state"), 12, false))
	out := []string{head}
	start, end := m.listWindow(len(m.sessions))
	for i := start; i < end; i++ {
		s := m.sessions[i]
		if i == m.cursor {
			state := m.sessionState(s)
			plain := "> " + padCol(short(s.ID), 10, false) + "  " + padCol(s.Surface, 8, false) + "  " +
				padCol(s.Core, 9, false) + "  " + padCol(strconv.Itoa(s.Mode), 5, true) + "  " + padCol(truncEllipsis(state, 12), 12, false)
			plain = "▸" + plain[1:]
			out = append(out, rs.rowSel.Render(rs.title.Render(plain)))
			continue
		}
		stateStyle, state := rs.green, m.sessionState(s)
		if !s.Alive {
			stateStyle = rs.red
		} else if s.Surface == surfaceBrowser {
			stateStyle = rs.dim
		}
		row := "  " + rs.text.Render(padCol(short(s.ID), 10, false)) + "  " + rs.dim.Render(padCol(s.Surface, 8, false)) + "  " +
			rs.dim.Render(padCol(s.Core, 9, false)) + "  " + rs.dim.Render(padCol(strconv.Itoa(s.Mode), 5, true)) + "  " +
			stateStyle.Render(padCol(truncEllipsis(state, 12), 12, false))
		out = append(out, row)
	}
	return out
}

// richTrafficLines colours the traffic view: download cyan, upload magenta.
func (m Model) richTrafficLines(w int) []string {
	rs := m.rs
	if m.conn == nil {
		return m.emptyRich(w, m.nothing("tui.traffic.none", "tui.traffic.none.how"))
	}
	if !m.trafOK {
		if m.connMeta.Core == "xray" {
			return m.emptyRich(w, m.nothing("tui.traffic.unsupported", "tui.traffic.unsupported.why"))
		}
		return m.emptyRich(w, m.nothing("tui.traffic.waiting", "tui.traffic.waiting.why"))
	}
	return m.trafficLines(w, &rs)
}
