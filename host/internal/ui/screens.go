package ui

import (
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"noctis/internal/present"
)

// routesBody renders the routing profiles (screen 2, §5.2): name, source, rule
// count, the active one marked. The rule set of the selected profile belongs in
// the detail panel, which arrives with the split layout.
func (m Model) routesBody() []string {
	if len(m.profiles) == 0 {
		return m.emptyFlat(m.width, m.emptyRoutes())
	}
	// Four leading columns, not three: the rows spend caret, in-use mark and a
	// space before the name, and a header a column short of them puts every
	// value one place right of the word that names it.
	head := "    " + padCol(m.colHead("tui.col.name"), 28, false) + "  " +
		padCol(m.colHead("tui.col.source"), 10, false) + "  " + padCol(m.colHead("tui.col.rules"), 8, true)
	out := []string{head}
	start, end := m.listWindow(len(m.profiles))
	for i := start; i < end; i++ {
		p := m.profiles[i]
		// The in-use mark is ASCII on purpose: a bullet is East-Asian-ambiguous
		// and draws two cells on a terminal in wide mode, which would shift every
		// column to its right on that row alone.
		mark := " "
		if p.Active {
			mark = "*"
		}
		out = append(out, caret(i == m.cursor)+mark+" "+padCol(present.Line(p.Name), 28, false)+"  "+
			padCol(p.Source, 10, false)+"  "+padCol(strconv.Itoa(p.Rules), 8, true))
	}
	return out
}

// caret is the focus marker: a leading caret for the cursor row, else a space,
// keeping the same width so the columns do not shift.
func caret(focus bool) string {
	if focus {
		return "> "
	}
	return "  "
}

// tunnelsBody renders the observed sessions (screen 5): the registry as it is,
// with liveness. An empty list is not proof nothing runs — only that this
// reader saw no record (§5.2).
func (m Model) tunnelsBody() []string {
	if len(m.sessions) == 0 {
		return m.emptyFlat(m.width, m.emptyTunnels())
	}
	head := "  " + padCol(m.colHead("tui.col.session"), 10, false) + "  " + padCol(m.colHead("tui.col.surface"), 8, false) + "  " +
		padCol(m.colHead("tui.col.core"), 9, false) + "  " + padCol(m.colHead("tui.col.mode"), 5, true) + "  " + padCol(m.colHead("tui.col.state"), 12, false)
	out := []string{head}
	start, end := m.listWindow(len(m.sessions))
	for i := start; i < end; i++ {
		s := m.sessions[i]
		state := m.sessionState(s)
		out = append(out, caret(i == m.cursor)+padCol(short(s.ID), 10, false)+"  "+padCol(s.Surface, 8, false)+"  "+
			padCol(s.Core, 9, false)+"  "+padCol(strconv.Itoa(s.Mode), 5, true)+"  "+padCol(truncEllipsis(state, 12), 12, false))
	}
	return out
}

// short shortens an id to eight characters, matching the CLI.
func short(id string) string {
	if len(id) >= 8 {
		return id[:8]
	}
	return id
}

// logBody renders the active session's log (screen 4): the core's output,
// sanitised, under a header that says what the view is doing — following the
// tail or held still, which level it is filtered to, how much of the log it is
// showing, and how many lines the ring has dropped (§5.4, §5.12). With no
// session it explains how to start one or shows the last connect error.
func (m Model) logBody(n int) []string {
	out := []string{m.logHeader()}
	if len(m.connLog) == 0 {
		switch {
		case m.connErr != "":
			return append(out, "", "  "+m.connErr)
		case m.conn != nil:
			return append(out, "", "  "+m.cat.T("tui.log.waiting"))
		}
		return append(out, "", "  "+m.cat.T("tui.log.empty"))
	}
	lines := m.logLines()
	if len(lines) == 0 {
		return append(out, "", "  "+m.cat.T("tui.log.filtered"))
	}
	start := m.logStart()
	end := start + n - 1 // the header takes a row
	if end > len(lines) {
		end = len(lines)
	}
	for _, line := range lines[start:end] {
		out = append(out, "  "+line)
	}
	return out
}

// logHeader is the log's own column-header row: the follow state, the level
// filter, the window into the log, and the dropped count when there is one.
func (m Model) logHeader() string {
	state := "tui.log.paused"
	if m.logFollow {
		state = "tui.log.following"
	}
	shown, total := len(m.logLines()), len(m.connLog)
	head := "  " + m.cat.T("tui.log.head",
		"state", m.cat.T(state),
		"level", m.cat.T("tui.log.level."+logLevelName(m.logLevel)),
		"shown", shown, "total", total)
	if m.logDropped > 0 {
		head += m.cat.N("tui.log.dropped", m.logDropped)
	}
	return head
}

// logLevelName is the catalog suffix for a level filter.
func logLevelName(level int) string {
	switch level {
	case logLevelInfo:
		return "info"
	case logLevelWarn:
		return "warn"
	case logLevelError:
		return "error"
	}
	return "all"
}

// trafficBody renders the live session's traffic (screen 3): download and
// upload speed with cumulative totals. A core without a stats controller (xray)
// says so; before the first sample it waits (§«Статистика»: no fake zero).
func (m Model) trafficBody(w int) []string {
	if m.conn == nil {
		return m.emptyFlat(w, m.nothing("tui.traffic.none", "tui.traffic.none.how"))
	}
	if !m.trafOK {
		if m.connMeta.Core == "xray" {
			return m.emptyFlat(w, m.nothing("tui.traffic.unsupported", "tui.traffic.unsupported.why"))
		}
		return m.emptyFlat(w, m.nothing("tui.traffic.waiting", "tui.traffic.waiting.why"))
	}
	return m.trafficLines(w, nil)
}

// trafficLines is the live session's traffic: the two rates and the peak, a
// sparkline apiece for the minutes behind them, and a row of tiles for the
// totals and the session itself. style, when given, paints it for the rich
// path; the flat path passes nil and gets the same words.
func (m Model) trafficLines(w int, rs *richStyles) []string {
	paint := func(style func(richStyles) lipgloss.Style, s string) string {
		if rs == nil {
			return s
		}
		return style(*rs).Render(s)
	}
	cyan := func(s string) string { return paint(func(r richStyles) lipgloss.Style { return r.cyan }, s) }
	magenta := func(s string) string { return paint(func(r richStyles) lipgloss.Style { return r.magenta }, s) }
	dim := func(s string) string { return paint(func(r richStyles) lipgloss.Style { return r.dim }, s) }
	title := func(s string) string { return paint(func(r richStyles) lipgloss.Style { return r.title }, s) }

	down, up := m.downHist.slice(), m.upHist.slice()
	peak := m.downHist.max()
	if u := m.upHist.max(); u > peak {
		peak = u
	}
	// The two sparklines share one scale: drawn against their own maxima they
	// would say the upload matched the download whenever both were steady.
	axisW := present.Width(fmtBytes(peak))
	if l := present.Width(fmtBytes(0)); l > axisW {
		axisW = l
	}
	graphW := w - axisW - 5
	if graphW < 8 {
		graphW = 8
	}
	head := "  " + cyan(m.cat.T("tui.traffic.down", "speed", fmtRate(m.trafDownSpeed))) + "   " +
		magenta(m.cat.T("tui.traffic.up", "speed", fmtRate(m.trafUpSpeed)))
	if peak > 0 {
		head += "   " + dim(m.cat.T("tui.traffic.peak", "speed", fmtRate(peak)))
	}
	out := []string{"", head, ""}
	// The graph needs something to draw. One sample is a dot, not a shape, so
	// until there are two the screen shows the numbers alone rather than a line
	// that suggests history it does not have.
	if len(down) > 1 {
		window := fmtSpan(trafficWindow())
		out = append(out,
			"  "+dim(padCol(fmtBytes(peak), axisW, true))+"  "+cyan(spark(down, peak, graphW)),
			"  "+dim(padCol("0", axisW, true))+"  "+magenta(spark(up, peak, graphW)),
			"  "+dim(padCol("", axisW, true)+"  "+padCol("-"+window, graphW-3, false)+"now"),
			"")
	}
	// The tiles: what the session has moved, and what it is.
	tiles := [][2]string{
		{m.cat.T("tui.traffic.tile.down"), fmtBytes(m.trafDown)},
		{m.cat.T("tui.traffic.tile.up"), fmtBytes(m.trafUp)},
		{m.cat.T("tui.traffic.tile.core"), present.Line(m.connMeta.Core)},
		{m.cat.T("tui.traffic.tile.endpoint"), m.firstEndpoint()},
	}
	tileW := (w - 4) / len(tiles)
	if tileW < 12 {
		tileW = 12
	}
	var caps, vals strings.Builder
	caps.WriteString("  ")
	vals.WriteString("  ")
	for _, t := range tiles {
		caps.WriteString(dim(padCol(strings.ToUpper(t[0]), tileW, false)))
		vals.WriteString(title(padCol(truncEllipsis(t[1], tileW-1), tileW, false)))
	}
	return append(out, caps.String(), vals.String())
}

// firstEndpoint is the session's listening address, or a dash before one is
// known. Mode 3 has none for apps: the whole machine is captured.
func (m Model) firstEndpoint() string {
	if m.connMeta.Mode == 3 {
		return m.cat.T("tui.status.captured")
	}
	if len(m.connMeta.Endpoints) == 0 {
		return dash
	}
	return present.Line(m.connMeta.Endpoints[0])
}
