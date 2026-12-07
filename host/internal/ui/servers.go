package ui

import (
	"strconv"
	"strings"

	"noctis/internal/app"
	"noctis/internal/present"
)

// The server-cell primitives shared by the flat and rich servers screens
// (servers_master.go builds the master-detail layout from these): the state
// word, the latency cell with no fake zero, and the small column helpers.

// serverState is the text state shown in the list: the connected server is
// ACTIVE, one being connected is WAIT, an unrunnable one is UNSUPP, the rest
// IDLE. Colour only reinforces these; stateWord turns it into the bracketless
// word the table shows.
func (m Model) serverState(s app.ServerSummary) string {
	switch {
	case m.conn != nil && s.ID == m.connMeta.ServerID:
		return "[ACTIVE]"
	case m.connecting && s.ID == m.connectID:
		return "[ WAIT ]"
	case len(s.Unsupported) > 0:
		return "[UNSUPP]"
	}
	return "[ IDLE ]"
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

// latencyCell renders the latency column for a server: a pending marker while a
// ping is in flight, the milliseconds when one succeeded, a short reason when it
// failed, and a dash when it was never measured. There is no fake zero (§5.3).
func (m Model) latencyCell(id string) string {
	if m.pinging[id] {
		return m.glyphs.Ellipsis()
	}
	r, ok := m.latency[id]
	if !ok {
		return dash
	}
	if r.OK {
		return strconv.FormatInt(r.LatencyMs, 10) + "ms"
	}
	switch r.Error {
	case "timeout":
		return m.cat.T("tui.lat.timeout")
	case "no endpoint":
		return m.cat.T("tui.lat.noEndpoint")
	default:
		return m.cat.T("tui.lat.unreachable")
	}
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
