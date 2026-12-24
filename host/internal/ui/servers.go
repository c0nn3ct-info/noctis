package ui

import (
	"strconv"
	"strings"

	"noctis/internal/app"
	"noctis/internal/present"
)

// The server-cell primitives of the servers table (servers_master.go builds the
// layout from these): the state word, the latency cell with no fake zero, and the
// small column helpers.

// serverState is the word in the state column and what it means. Most servers
// are simply not in use, and a column of "idle" says that about each of them at
// the cost of hiding the one that is: the cell is empty unless there is something
// to say.
func (m Model) serverState(s app.ServerSummary) (string, tone) {
	switch {
	case m.connecting && s.ID == m.connectID:
		return m.cat.T("tui.state.connecting"), toneBusy
	case m.stopping && m.pendingConnect == s.ID:
		return m.cat.T("tui.state.connecting"), toneBusy
	case s.ID == m.connMeta.ServerID && m.tunModal():
		// The list must not say "connected" under a card that says nothing gets
		// through, or that traffic leaves outside the tunnel.
		if m.tunEnded() {
			return m.cat.T("tui.state.ended"), toneBad
		}
		return m.cat.T("tui.state.blocked"), toneBad
	case s.ID == m.connMeta.ServerID && m.tunRecovering():
		return m.cat.T("tui.state.connecting"), toneBusy
	case m.conn != nil && s.ID == m.connMeta.ServerID:
		switch m.checkShown() {
		case checkRunning:
			return m.cat.T("tui.state.checking"), toneBusy
		case checkBad:
			return m.cat.T("tui.state.deaf"), toneBad
		}
		return m.cat.T("tui.state.connected"), toneGood
	case s.Sentinel != "":
		return m.cat.T("tui.state.placeholder"), toneWarn
	case len(s.Unsupported) > 0:
		return m.cat.T("tui.state.unsupported"), toneWarn
	}
	return "", toneDim
}

// nameColumn is a server name sanitised and padded to the column width.
func nameColumn(name string, nameW int) string {
	return padCol(present.Line(name), nameW, false)
}

// padCol truncates then pads a cell to width, right-aligned when asked.
func padCol(s string, w int, right bool) string {
	s = present.TruncateWidth(s, w)
	gap := w - present.Width(s)
	if gap <= 0 {
		return s
	}
	pad := ""
	for i := 0; i < gap; i++ {
		pad += " "
	}
	if right {
		return pad + s
	}
	return s + pad
}

// latencyCell is the latency column for a server and how it should read: a
// pending marker while a check is in flight, the milliseconds when one succeeded,
// a short reason when it failed, and a dash when it was never measured. There is
// no fake zero (§5.3), and a server a TCP check cannot measure says so rather
// than reading as down. A good figure takes no colour; only a slow one asks to be
// noticed.
func (m Model) latencyCell(s app.ServerSummary) (string, tone) {
	if s.UDP {
		return m.cat.T("tui.lat.udp"), toneDim
	}
	if m.pinging[s.ID] {
		return m.glyphs.Ellipsis(), toneBusy
	}
	r, ok := m.latency[s.ID]
	switch {
	case !ok:
		return dash, toneDim
	case r.OK && r.LatencyMs >= latencyBad:
		return fmtLatency(r.LatencyMs), toneBad
	case r.OK && r.LatencyMs >= latencyWarn:
		return fmtLatency(r.LatencyMs), toneWarn
	case r.OK:
		return fmtLatency(r.LatencyMs), toneText
	case r.Error == "timeout":
		return m.cat.T("tui.lat.timeout"), toneBad
	case r.Error == "no endpoint":
		return m.cat.T("tui.lat.noEndpoint"), toneBad
	}
	return m.cat.T("tui.lat.unreachable"), toneBad
}

// fmtLatency is a measured round trip. A connection inside the machine or the
// house can take less than the clock's step, and "0 ms" would read as no
// measurement at all.
func fmtLatency(ms int64) string {
	if ms < 1 {
		return "<1 ms"
	}
	return strconv.FormatInt(ms, 10) + " ms"
}

// shortProto maps a long protocol name to its documented short label.
func shortProto(p string) string {
	switch p {
	case "shadowsocks":
		return "ss"
	case "wireguard":
		return "wg"
	case "shadowtls":
		return "stls"
	}
	return p
}

// colHead is a table's column caption: the catalog string in upper case, the
// way aria2t writes them, so a header never reads as data. Casing is applied at
// render rather than stored, since the same key labels a field in the detail
// panel where title case is right; a locale whose casing rules differ gets its
// own key rather than a special case here.
func (m Model) colHead(key string) string { return strings.ToUpper(m.cat.T(key)) }
