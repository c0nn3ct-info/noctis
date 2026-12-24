package ui

import (
	"strconv"
	"strings"

	"noctis/internal/app"
	"noctis/internal/present"
)

// The list screens other than Servers: routing, the live session's traffic, its
// log, and every session on the machine. Each is laid out once with paint, so the
// coloured frame and the plain one say the same words.

// routingRows is how many lines the Routes screen spends on the routing mode over
// the list of profiles: the choice, what it means, and a blank.
const routingRows = 3

// profileInUse is the routing profile in use, ok only when there is one.
func (m Model) profileInUse() (app.ProfileSummary, bool) {
	for i := range m.profiles {
		if m.profiles[i].Active {
			return m.profiles[i], true
		}
	}
	return app.ProfileSummary{}, false
}

// activeProfile is the name of the routing profile in use.
func (m Model) activeProfile() (string, bool) {
	p, ok := m.profileInUse()
	return present.Line(p.Name), ok
}

// effectiveRouting is the routing a connection is started with. Rules with no
// profile in use is global, as it is for the commands (store.RoutingInForce).
func (m Model) effectiveRouting() string {
	mode := m.routingMode()
	if _, ok := m.activeProfile(); mode == "rules" && !ok {
		return "global"
	}
	return mode
}

// routingLines is the routing mode: the three choices with their keys, the one in
// force marked, and what it does.
func (m Model) routingLines(w int) []string {
	cur := m.effectiveRouting()
	line := " " + m.paint(toneDim, m.cat.T("tui.routing.title"))
	for _, c := range [][3]string{
		{"global", "G", "tui.routing.global"}, {"rules", "R", "tui.routing.rules"}, {"direct", "D", "tui.routing.direct"},
	} {
		mark, label := " ", toneDim
		if c[0] == cur {
			mark, label = m.cardMark(false), toneStrong
		}
		line += "   " + m.paint(toneGood, mark) + m.paint(toneKey, c[1]) + " " + m.paint(label, m.cat.T(c[2]))
	}
	what := ""
	switch p, _ := m.profileInUse(); cur {
	case "global":
		what = m.cat.T("tui.routing.global.what")
	case "rules":
		key := "tui.routing.rules.what"
		if p.Final == "proxy" {
			key = "tui.routing.rules.rest"
		}
		what = m.cat.T(key, "name", present.Line(p.Name))
	case "direct":
		what = m.cat.T("tui.routing.direct.what")
	}
	return []string{line, " " + m.paint(toneText, truncEllipsis(what, w-1))}
}

// routesBody renders the routing profiles (screen 2, §5.2): name, source, rule
// count, the one in use marked.
func (m Model) routesBody(w int) []string {
	if len(m.profiles) == 0 {
		return m.emptyLines(w, m.nothing("tui.empty.routes", "tui.empty.routes.why", "tui.empty.routes.make"))
	}
	const sourceW, rulesW = 12, 5
	nameW := clamp(w-serverMarkW-2-sourceW-2-rulesW, 12, 32)
	out := []string{m.paint(toneDim, strings.Repeat(" ", serverMarkW)+padCol(m.colHead("tui.col.name"), nameW, false)+"  "+
		padCol(m.colHead("tui.col.source"), sourceW, false)+"  "+padCol(m.colHead("tui.col.rules"), rulesW, true))}
	start, end := m.listWindow(len(m.profiles))
	for i := start; i < end; i++ {
		p, focused := m.profiles[i], i == m.cursor
		mark := " "
		if p.Active {
			mark = m.cardMark(false)
		}
		row := m.markCells(focused, toneGood, mark) +
			m.paintRow(focused, toneText, nameColumn(p.Name, nameW)) +
			m.paintRow(focused, toneDim, "  "+padCol(m.profileSource(p.Source), sourceW, false)+"  "+padCol(strconv.Itoa(p.Rules), rulesW, true))
		out = append(out, m.selectFlat(focused, row))
	}
	return out
}

// markCells is the three columns before a name: the cursor's mark, the row's own
// in tone t, and a space.
func (m Model) markCells(focused bool, t tone, mark string) string {
	caret := " "
	if focused {
		caret = strings.TrimSpace(m.caretMark())
	}
	return m.paintRow(focused, toneKey, caret) + m.paintRow(focused, t, mark) + m.paintRow(focused, toneText, " ")
}

// tunnelsBody renders the observed sessions (screen 5): the registry as it is,
// with liveness, each by the server it runs to. An empty list is not proof nothing
// runs — only that this reader saw no record (§5.2).
func (m Model) tunnelsBody(w int) []string {
	if len(m.sessions) == 0 {
		return m.emptyLines(w, m.nothing("tui.empty.tunnels", "tui.empty.tunnels.why"))
	}
	surfaceW, coreW, reachW, stateW := 14, 9, 13, 13
	fixed := serverMarkW + 2 + surfaceW + 2 + reachW + 2 + stateW
	if w-fixed-2-coreW < 16 {
		coreW = 0 // the core is in the details; the name is what a row is found by
	} else {
		fixed += 2 + coreW
	}
	nameW := clamp(w-fixed, 8, 32)
	head := strings.Repeat(" ", serverMarkW) + padCol(m.colHead("tui.col.server"), nameW, false) + "  " + padCol(m.colHead("tui.col.state"), stateW, false) +
		"  " + padCol(m.colHead("tui.col.reach"), reachW, false) + "  " + padCol(m.colHead("tui.col.surface"), surfaceW, false)
	if coreW > 0 {
		head += "  " + padCol(m.colHead("tui.col.core"), coreW, false)
	}
	out := []string{m.paint(toneDim, head)}
	start, end := m.listWindow(len(m.sessions))
	for i := start; i < end; i++ {
		s, focused := m.sessions[i], i == m.cursor
		state, stateTone := m.sessionState(s)
		mark := " "
		if m.ownSession(s) {
			mark = m.cardMark(false)
		}
		row := m.markCells(focused, toneGood, mark) + m.paintRow(focused, toneText, nameColumn(sessionName(s), nameW)+"  ") +
			m.paintRow(focused, stateTone, padCol(truncEllipsis(state, stateW), stateW, false)) +
			m.paintRow(focused, toneDim, "  "+padCol(m.reachName(s.Mode), reachW, false)+"  "+padCol(truncEllipsis(m.openedBy(s), surfaceW), surfaceW, false))
		if coreW > 0 {
			row += m.paintRow(focused, toneDim, "  "+padCol(present.Line(s.Core), coreW, false))
		}
		out = append(out, m.selectFlat(focused, row))
	}
	return out
}

// sessionName is what a session is called on the screen: its server, or the short
// form of its id when the record has no name.
func sessionName(s Session) string {
	if name := present.Line(s.Server); name != "" {
		return name
	}
	return short(s.ID)
}

// openedBy is what started a session, as the reader knows it. The registry calls
// everything noctis runs by itself "system", this window and `noctis up` alike.
func (m Model) openedBy(s Session) string {
	switch {
	case m.ownSession(s):
		return m.cat.T("tui.opened.here")
	case s.Surface == surfaceBrowser:
		return m.cat.T("session.surface.browser")
	case s.Surface == "run":
		return m.cat.T("tui.opened.run")
	case s.Surface == "system":
		return m.cat.T("tui.opened.noctis")
	}
	return present.Line(s.Surface)
}

// ownSession reports whether a session is the one this interface runs.
func (m Model) ownSession(s Session) bool {
	return m.conn != nil && s.ID != "" && s.ID == m.connMeta.ID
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
// showing, and how many lines the ring has dropped (§5.4, §5.12). With no output
// it says why there is none, or how the last connection ended.
func (m Model) logBody(w, n int) []string {
	out := []string{m.paint(toneDim, m.logHeader())}
	if len(m.connLog) == 0 {
		if m.connErr != "" && !m.connecting {
			out = append(out, "", "  "+m.paint(toneStrong, m.connCard().title), "")
			for _, ln := range wrapWidth(m.connErr, w-4) {
				out = append(out, "  "+m.paint(toneText, ln))
			}
			return out
		}
		text := m.cat.T("tui.log.empty")
		switch {
		case m.connecting:
			text = m.cat.T("tui.card.connecting.what")
		case m.conn != nil:
			text = m.cat.T("tui.log.waiting")
		}
		for _, ln := range append([]string{""}, wrapWidth(text, w-4)...) {
			out = append(out, "  "+m.paint(toneText, ln))
		}
		return out
	}
	if len(m.logLines()) == 0 {
		return append(out, "", "  "+m.paint(toneText, m.cat.T("tui.log.filtered")))
	}
	for _, row := range m.logRows(n - 1) { // the header takes a row
		out = append(out, strings.Repeat(" ", logIndent)+m.paint(row.tone, row.text))
	}
	return out
}

// logTone colours a line by the level the core gave it. Ordinary output stays
// ordinary: a page where everything is coloured hides the line that matters.
func logTone(line string) tone {
	switch lineLevel(line) {
	case logLevelError:
		return toneBad
	case logLevelWarn:
		return toneWarn
	case logLevelAll:
		return toneDim
	}
	return toneText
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

// trafficBody renders the live session (screen 3): the two rates and the shape of
// the minutes behind them, then what the session is — its totals, how far it
// reaches, the addresses it listens on, and how to use them. A core that counts
// nothing (xray) says so and still shows the rest: the addresses are what a
// reader most often comes here for (§«Статистика»: no fake zero).
func (m Model) trafficBody(w, n int) []string {
	if m.conn == nil {
		return m.emptyLines(w, m.nothing("tui.traffic.none", "tui.traffic.none.how"))
	}
	var out []string
	session := m.sessionLines(w)
	switch {
	case m.trafOK:
		out = m.rateLines(w)
		if len(out)+1+len(session) > n {
			out = out[:2] // on a short frame the graph gives way to the addresses
		}
	case m.connMeta.Core == "xray":
		out = m.emptyLines(w, m.nothing("tui.traffic.unsupported", "tui.traffic.unsupported.why"))
	default:
		out = m.emptyLines(w, m.nothing("tui.traffic.waiting", "tui.traffic.waiting.why"))
	}
	return append(append(out, ""), session...)
}

// rateLines is the two rates and the peak, and a sparkline apiece for the minutes
// behind them.
func (m Model) rateLines(w int) []string {
	down, up := m.downHist.slice(), m.upHist.slice()
	// The two sparklines share one scale: drawn against their own maxima they
	// would say the upload matched the download whenever both were steady.
	peak := maxInt64(m.downHist.max(), m.upHist.max())
	axisW := present.Width(m.rate(peak))
	graphW := maxInt(w-axisW-5, 8)
	head := "  " + m.paint(toneDown, m.cat.T("tui.traffic.down", "speed", m.rate(m.trafDownSpeed))) + "   " +
		m.paint(toneUp, m.cat.T("tui.traffic.up", "speed", m.rate(m.trafUpSpeed)))
	if peak > 0 {
		head += "   " + m.paint(toneDim, m.cat.T("tui.traffic.peak", "speed", m.rate(peak)))
	}
	out := []string{"", head}
	// The graph needs something to draw. One sample is a dot, not a shape, so
	// until there are two the screen shows the numbers alone rather than a line
	// that suggests history it does not have.
	if len(down) > 1 && peak > 0 {
		now := m.cat.T("tui.traffic.now")
		out = append(out, "",
			"  "+m.paint(toneDim, padCol(m.rate(peak), axisW, true))+"  "+m.paint(toneDown, spark(down, peak, graphW)),
			"  "+m.paint(toneDim, padCol("0", axisW, true))+"  "+m.paint(toneUp, spark(up, peak, graphW)),
			"  "+m.paint(toneDim, padCol("", axisW, true)+"  "+padCol("-"+fmtSpan(trafficWindow()), graphW-present.Width(now), false)+now))
	}
	return out
}

// sessionLines is what the live session is, a labelled line apiece. The addresses
// are given whole: they are there to be copied into another program.
func (m Model) sessionLines(w int) []string {
	const labelW = 12
	var out []string
	add := func(label, value string) {
		if value == "" {
			return
		}
		out = append(out, "  "+m.paint(toneDim, padCol(label, labelW, false))+m.paint(toneText, truncEllipsis(value, w-labelW-2)))
	}
	add(m.cat.T("tui.traffic.tile.server"), present.Line(m.connMeta.Server))
	add(m.cat.T("tui.traffic.tile.check"), m.checkLine())
	if m.checkShown() == checkOK {
		add(m.cat.T("tui.traffic.tile.exit"), m.exitPlace())
	}
	if d, ok := m.since(m.connectedAt); ok {
		add(m.cat.T("tui.traffic.tile.time"), m.fmtAge(d))
	}
	if m.trafOK {
		add(m.cat.T("tui.traffic.tile.total"), m.cat.T("tui.traffic.totals", "down", fmtBytes(m.trafDown), "up", fmtBytes(m.trafUp)))
	}
	add(m.cat.T("tui.traffic.tile.reach"), fitText(w-labelW-2, m.reachForms(m.connMeta.Mode)...))
	add(m.cat.T("tui.traffic.tile.core"), strings.TrimSpace(present.Line(m.connMeta.Core)+" "+present.Line(m.connMeta.Version)))
	if m.connMeta.Mode != 3 {
		label := m.cat.T("tui.traffic.tile.endpoint")
		for _, e := range m.connMeta.Endpoints {
			add(label, present.Line(e))
			label = ""
		}
		if len(m.connMeta.Endpoints) > 0 {
			out = append(out, "")
			for _, ln := range wrapWidth(m.cat.T("tui.traffic.use"), w-4) {
				out = append(out, "  "+m.paint(toneDim, ln))
			}
		}
	}
	return out
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// minInt is the smaller of two ints.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// firstEndpoint is the session's listening address, or a dash before one is
// known. Mode 3 has none for apps: the whole machine is captured.
func (m Model) firstEndpoint() string {
	if m.connMeta.Mode == 3 || len(m.connMeta.Endpoints) == 0 {
		return dash
	}
	return present.Line(m.connMeta.Endpoints[0])
}
