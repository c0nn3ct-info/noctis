package ui

import (
	"net/url"
	"strings"

	"noctis/internal/app"
	"noctis/internal/present"
)

// The servers screen is master-detail (§5.3, reshaped after the aria2t review):
// under the connection card, a left pane lists the subscriptions and the manual
// bucket; the right pane is the servers of the one the left cursor points at,
// under a line that says how that subscription is doing. The server table leads
// with the name — the one column a reader picks a row by — then what decides
// between two of them, latency and state, then protocol and transport. The name
// held the last column while an emoji cluster could be measured two columns and
// drawn four (see present.splitEmojiZWJ); with the measurement and the drawing
// agreed the name is safe to lead with, and the column is sized to the widest
// name in the group so the fixed columns sit next to it rather than out at the
// right edge.

// paneFocus is which side of the master-detail split has the cursor.
type paneFocus int

const (
	paneSubs    paneFocus = iota // the left subscriptions pane
	paneServers                  // the right servers pane
)

// subEntry is one row of the left pane: a subscription, or the manual bucket.
type subEntry struct {
	key    string // groupKeyOf value: "sub:<id>" or "manual"
	id     string // subscription id; empty for the manual bucket
	name   string // display name
	count  int    // servers under it, whatever is being searched for
	found  int    // the ones the search leaves, all of them with none on
	source string // "subscription" | "manual"
}

// groupKeyOf is the stable key a server groups under: its subscription, or the
// manual bucket. The key is not shown; the name is.
func groupKeyOf(s app.ServerSummary) string {
	if s.SubscriptionID != "" {
		return "sub:" + s.SubscriptionID
	}
	return "manual"
}

// subscriptions is the left pane: subscriptions in the order the store keeps
// them, the manual bucket last. The names and the order come from the
// subscriptions themselves, so one that has brought no server yet is still in the
// list to be refreshed or removed, and one a search finds nothing in stays where
// it was.
func (m Model) subscriptions() []subEntry {
	var order []string
	byKey := map[string]*subEntry{}
	add := func(key, id, name string) *subEntry {
		if e, ok := byKey[key]; ok {
			return e
		}
		e := &subEntry{key: key, id: id, name: name, source: "subscription"}
		if id == "" {
			e.source, e.name = "manual", m.cat.T("tui.group.manual")
		} else if name == "" {
			e.name = id
		}
		byKey[key] = e
		order = append(order, key)
		return e
	}
	for _, sub := range m.subs {
		add("sub:"+sub.ID, sub.ID, subName(sub))
	}
	hits := m.hits()
	for i := range m.servers {
		s := m.servers[i]
		e := add(groupKeyOf(s), s.SubscriptionID, s.Subscription)
		e.count++
		if hits == nil || hits[i] {
			e.found++
		}
	}
	out := make([]subEntry, 0, len(order))
	for _, k := range order {
		if k != "manual" {
			out = append(out, *byKey[k])
		}
	}
	if e, ok := byKey["manual"]; ok {
		out = append(out, *e)
	}
	return out
}

// subName is what a subscription is called. One added without a name is stored
// under its address's host, and a panel usually says what it is called: the title
// says more than the host does. A name the reader gave stands.
func subName(sub app.SubscriptionSummary) string {
	if sub.ProfileTitle == "" {
		return sub.Name
	}
	if u, err := url.Parse(sub.URL); err == nil && u.Hostname() == sub.Name {
		return sub.ProfileTitle
	}
	return sub.Name
}

// subTitle is what the subscription with an id is called, or the name given when
// it is not in the list.
func (m Model) subTitle(id, name string) string {
	for i := range m.subs {
		if m.subs[i].ID == id {
			name = subName(m.subs[i])
		}
	}
	return present.Line(name)
}

// subSummary is what the panel last said about the selected subscription.
func (m Model) subSummary() (app.SubscriptionSummary, bool) {
	id := strings.TrimPrefix(m.selectedSubKey(), "sub:")
	for i := range m.subs {
		if m.subs[i].ID == id {
			return m.subs[i], true
		}
	}
	return app.SubscriptionSummary{}, false
}

// selectedSubKey is the group key of the subscription the left cursor points at,
// clamped into range. Empty when the library is empty.
func (m Model) selectedSubKey() string {
	subs := m.subscriptions()
	if len(subs) == 0 {
		return ""
	}
	return subs[clamp(m.subCursor, 0, len(subs)-1)].key
}

// subServers is the right pane: the servers of the selected subscription, after
// the search, in the order the reader asked for.
func (m Model) subServers() []app.ServerSummary {
	key := m.selectedSubKey()
	if key == "" {
		return nil
	}
	hits := m.hits()
	out := make([]app.ServerSummary, 0, len(m.servers))
	for i := range m.servers {
		s := m.servers[i]
		if groupKeyOf(s) != key || hits != nil && !hits[i] {
			continue
		}
		out = append(out, s)
	}
	if m.sortLatency {
		m.sortByLatency(out)
	}
	return out
}

// serversSplit reports whether the current width shows both panes; below it the
// screen is a single full-width table.
func (m Model) serversSplit() bool {
	subs := m.subscriptions()
	if len(subs) == 0 {
		return false
	}
	w := m.serversWide()
	return w >= m.subsPaneWidth(subs, w)+3+minServerTable
}

// onServersPane reports whether server actions (connect, ping one, edit, remove,
// copy, details) apply: the servers pane has focus, or the layout is a single
// full-width table where the servers are the only thing shown.
func (m Model) onServersPane() bool {
	return m.pane == paneServers || !m.serversSplit()
}

// focusedServer is the server under the right-pane cursor, ok only when the
// servers pane is the active one and the cursor is in range.
func (m Model) focusedServer() (app.ServerSummary, bool) {
	if m.screen != ScreenServers || !m.onServersPane() {
		return app.ServerSummary{}, false
	}
	ss := m.subServers()
	if m.cursor < 0 || m.cursor >= len(ss) {
		return app.ServerSummary{}, false
	}
	return ss[m.cursor], true
}

// groupServers is every server in a group, from the unfiltered library, so a group
// action (a subscription-wide check) covers filtered-out members too.
func (m Model) groupServers(key string) []app.ServerSummary {
	var out []app.ServerSummary
	for i := range m.servers {
		if groupKeyOf(m.servers[i]) == key {
			out = append(out, m.servers[i])
		}
	}
	return out
}

// clampSubCursor keeps the left cursor in range.
func (m *Model) clampSubCursor() {
	n := len(m.subscriptions())
	if n == 0 {
		m.subCursor = 0
		return
	}
	if m.subCursor < 0 {
		m.subCursor = 0
	}
	if m.subCursor >= n {
		m.subCursor = n - 1
	}
}

// clamp bounds v to [lo, hi].
func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// subsPaneWidth is the left pane width: wide enough for the longest name and its
// count, capped so the table keeps room, and floored so a short name still reads.
func (m Model) subsPaneWidth(subs []subEntry, w int) int {
	max := 0
	for _, e := range subs {
		lw := present.Width(present.Line(e.name)) + len(itoaRich(e.count)) + 5 // caret, spaces, "()"
		if lw > max {
			max = lw
		}
	}
	if max < 16 {
		max = 16
	}
	if max > 32 {
		max = 32
	}
	if lim := w - minServerTable; max > lim {
		max = lim
	}
	if max < 12 {
		max = 12
	}
	return max
}

// minServerTable is the narrowest right pane worth splitting for. The fixed
// columns spend thirty-six of it (the marks, latency, state, protocol and their
// gaps), so below this the name would be squeezed to nothing; the screen falls
// back to a single full-width table where the arrows step subscriptions.
const minServerTable = 52

// serverColW is the right-pane column widths, in the order they are drawn. A
// width of zero is a column left out.
type serverColW struct{ name, lat, state, proto, trans int }

// maxServerName caps the name column. Past it a wide terminal would spend its
// whole surplus on trailing blanks inside the name cell and push the rest out to
// the far right, away from the row they describe.
const maxServerName = 44

// serverMarkW is the columns before the name: the cursor's mark, the
// connection's, and a space.
const serverMarkW = 3

// serverCols is the right-pane column widths at table width w. The fixed columns
// keep their sizes; the name takes what is left, capped at maxServerName and
// shrunk to the widest name in the group so a subscription of short names draws a
// tight table. The width is measured over the group before the filter, so typing
// in the filter does not move the columns under the eye.
//
// The transport goes first when there is not room for everything: it is in the
// details, and nobody picks a server by it. It goes rather than cut the name
// short.
func (m Model) serverCols(w int) serverColW {
	c := serverColW{lat: 7, state: 11, proto: 9, trans: 9}
	widest := minInt(m.widestServerName(), maxServerName)
	if !m.latencyShown() {
		c.lat = 0
	}
	fixed := serverMarkW + 2 + c.state + 2 + c.proto
	if c.lat > 0 {
		fixed += c.lat + 2
	}
	if w-fixed-2-c.trans < minInt(widest, 24) {
		c.trans = 0
	} else {
		fixed += 2 + c.trans
	}
	c.name = maxInt(minInt(w-fixed, widest), 6)
	return c
}

// latencyShown reports whether the table has a latency column: the reader can
// switch it off. A store that has not been read yet has it.
func (m Model) latencyShown() bool { return m.pref("showLatency") != "false" }

// widestServerName is the widest name in the selected group, the header word
// included so the column never draws narrower than what titles it.
func (m Model) widestServerName() int {
	widest := present.Width(m.colHead("tui.col.name"))
	key := m.selectedSubKey()
	for i := range m.servers {
		if groupKeyOf(m.servers[i]) != key {
			continue
		}
		if n := present.Width(present.Line(m.servers[i].Name)); n > widest {
			widest = n
		}
	}
	return widest
}

// shortTransport maps a transport network to a compact label; empty (a protocol
// with no transport, like wireguard) reads as a dash.
func shortTransport(t string) string {
	t, _, _ = strings.Cut(t, " ") // the path and the host are in the details
	switch t {
	case "":
		return dash
	case "httpupgrade":
		return "httpup"
	case "splithttp":
		return "split"
	}
	return t
}

// subCell is the left-pane cell for a subscription (without the caret): the name
// padded, then how many servers it has, or how many of them a search has found, to
// exactly innerW.
func (m Model) subCell(e subEntry, innerW int) string {
	cnt := "(" + itoaRich(e.found) + ")"
	nameW := innerW - present.Width(cnt) - 1
	if nameW < 3 {
		nameW = 3
	}
	return padCol(present.Line(e.name), nameW, false) + " " + padCol(cnt, innerW-nameW-1, true)
}

// serverHeader is the right pane's column captions.
func (m Model) serverHeader(c serverColW) string {
	out := strings.Repeat(" ", serverMarkW) + padCol(m.colHead("tui.col.name"), c.name, false) + "  "
	if c.lat > 0 {
		out += padCol(m.colHead("tui.col.latency"), c.lat, true) + "  "
	}
	out += padCol(m.colHead("tui.col.state"), c.state, false) + "  " +
		padCol(m.colHead("tui.col.protocol"), c.proto, false)
	if c.trans > 0 {
		out += "  " + padCol(m.colHead("tui.col.transport"), c.trans, false)
	}
	return m.paint(toneDim, out)
}

// serverRow is one server, exactly w columns wide. The connected server carries a
// mark beside the cursor's own, so it is found in a long list by eye and stays
// marked under the cursor.
func (m Model) serverRow(focused bool, s app.ServerSummary, c serverColW, w int) string {
	word, stateTone := m.serverState(s)
	mark := " "
	if stateTone == toneGood || stateTone == toneBusy || m.deaf() && s.ID == m.connMeta.ServerID {
		mark = m.cardMark(false)
	}
	cell := func(t tone, text string) string { return m.paintRow(focused, t, text) }
	row := m.markCells(focused, stateTone, mark) + cell(toneText, nameColumn(s.Name, c.name)+"  ")
	used := serverMarkW + c.name + 2 + c.state + 2 + c.proto
	if c.lat > 0 {
		lat, latTone := m.latencyCell(s)
		row += cell(latTone, padCol(lat, c.lat, true)) + cell(toneText, "  ")
		used += c.lat + 2
	}
	row += cell(stateTone, padCol(word, c.state, false)) +
		cell(toneDim, "  "+padCol(shortProto(s.Protocol), c.proto, false))
	if c.trans > 0 {
		row += cell(toneDim, "  "+padCol(shortTransport(s.Transport), c.trans, false))
		used += 2 + c.trans
	}
	if gap := w - used; gap > 0 {
		row += cell(toneText, strings.Repeat(" ", gap))
	}
	return m.selectFlat(focused, row)
}

// selectFlat gives a focused row the flat path's selection style. With colour off
// that is the identity and the caret alone marks the row.
func (m Model) selectFlat(focused bool, row string) string {
	if m.rich || !focused {
		return row
	}
	return m.th.selection.Render(row)
}

// serversBody is the servers screen's work area, exactly n lines of w columns:
// the connection card over the two panes, or the first-run page when there is
// nothing to connect to.
func (m Model) serversBody(w, n int) []string {
	if len(m.subscriptions()) == 0 {
		return padLines(m.welcomeLines(w), w, n)
	}
	out := make([]string, 0, n)
	if card := m.cardView(w); len(card) > 0 {
		out = append(out, padLines(card, w, len(card))...)
		rule := strings.Repeat(m.glyphs.HLine(), w)
		if m.rich {
			rule = m.rs.divider.Render(rule)
		} else {
			rule = m.th.rule.Render(rule)
		}
		out = append(out, rule)
	}
	return append(out, m.serversPanes(w, n-len(out))...)
}

// serversPanes is the two panes side by side on a wide terminal, or the table
// alone below the split threshold.
func (m Model) serversPanes(w, n int) []string {
	subs := m.subscriptions()
	subsW := m.subsPaneWidth(subs, w)
	if w < subsW+3+minServerTable {
		return m.serversTable(w, n, false)
	}
	left := m.subPane(subs, subsW, n)
	right := m.serversTable(w-subsW-3, n, true)
	sep := " " + m.glyphs.VLine() + " "
	if m.rich {
		sep = m.rs.divider.Render(sep)
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = left[i] + sep + right[i]
	}
	return out
}

// subPane is the left pane: the caption, then the subscriptions. The one whose
// servers the right pane shows stays marked when the cursor is over there, so the
// table's subject is never in doubt.
func (m Model) subPane(subs []subEntry, w, n int) []string {
	lines := []string{m.paint(toneDim, "  "+padCol(m.colHead("tui.subs.title"), w-2, false))}
	start, end := windowAround(m.subCursor, len(subs), n-1)
	for i := start; i < end; i++ {
		cell := m.subCell(subs[i], w-2)
		switch {
		case i == m.subCursor && m.pane == paneSubs:
			lines = append(lines, m.selectFlat(true, m.paintRow(true, toneStrong, m.caretMark()+cell)))
		case i == m.subCursor:
			lines = append(lines, m.paint(toneKey, "  "+cell))
		case subs[i].found == 0 && subs[i].count > 0:
			lines = append(lines, m.paint(toneDim, "  "+cell)) // nothing is found in it
		default:
			lines = append(lines, m.paint(toneText, "  "+cell))
		}
	}
	return padLines(lines, w, n)
}

// serversTable is the server table: the line about its group, the captions, the
// rows.
func (m Model) serversTable(w, n int, split bool) []string {
	ss := m.subServers()
	c := m.serverCols(w)
	lines := []string{m.groupLine(w, split)}
	if len(ss) == 0 {
		return padLines(append(lines, m.emptyLines(w, m.emptyGroupState())...), w, n)
	}
	lines = append(lines, m.serverHeader(c))
	start, end := m.listWindow(len(ss))
	for i := start; i < end; i++ {
		lines = append(lines, m.serverRow(i == m.cursor && m.onServersPane(), ss[i], c, w))
	}
	return padLines(lines, w, n)
}

// windowAround is the [start,end) slice of total that keeps cursor visible in a
// page rows tall, without a stored scroll offset.
func windowAround(cursor, total, page int) (start, end int) {
	if page < 1 {
		page = 1
	}
	if cursor >= page {
		start = cursor - page + 1
	}
	end = start + page
	if end > total {
		end = total
	}
	if start < 0 {
		start = 0
	}
	return start, end
}

// serversWide is the width the servers screen is laid out in, so navigation and
// the mouse agree with the drawing about whether there is a left pane.
func (m Model) serversWide() int { return m.bodyWidth() }
