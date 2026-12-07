package ui

import (
	"strings"

	"noctis/internal/app"
	"noctis/internal/present"
)

// The servers screen is master-detail (§5.3, reshaped after the aria2t review):
// a left pane lists the subscriptions and the manual bucket; the right pane is
// the servers of the one the left cursor points at. The server table leads with
// the name — the one column a reader picks a row by — then protocol, transport,
// latency and state. The name held the last column while an emoji cluster could
// be measured two columns and drawn four (see present.splitEmojiZWJ); with the
// measurement and the drawing agreed the name is safe to lead with, and the
// column is sized to the widest name in the group so the fixed columns sit next
// to it rather than out at the right edge.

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
	count  int    // servers under it, from the unfiltered library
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

// subscriptions is the left pane: subscriptions in first-seen order, the manual
// bucket last. It reads the whole library, not the filtered view, so the pane is
// stable while the filter narrows the right pane, and the counts are the real
// totals.
func (m Model) subscriptions() []subEntry {
	var order []string
	byKey := map[string]*subEntry{}
	for i := range m.servers {
		s := m.servers[i]
		k := groupKeyOf(s)
		e, ok := byKey[k]
		if !ok {
			e = &subEntry{key: k}
			if s.SubscriptionID != "" {
				e.id, e.source = s.SubscriptionID, "subscription"
				e.name = s.Subscription
				if e.name == "" {
					e.name = s.SubscriptionID
				}
			} else {
				e.source = "manual"
				e.name = m.cat.T("tui.group.manual")
			}
			byKey[k] = e
			order = append(order, k)
		}
		e.count++
	}
	out := make([]subEntry, 0, len(order))
	var manual *subEntry
	for _, k := range order {
		if k == "manual" {
			manual = byKey[k]
			continue
		}
		out = append(out, *byKey[k])
	}
	if manual != nil {
		out = append(out, *manual)
	}
	return out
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
// the name filter.
func (m Model) subServers() []app.ServerSummary {
	key := m.selectedSubKey()
	if key == "" {
		return nil
	}
	q := strings.ToLower(m.filter)
	out := make([]app.ServerSummary, 0, len(m.servers))
	for i := range m.servers {
		s := m.servers[i]
		if groupKeyOf(s) != key {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.Name), q) {
			continue
		}
		out = append(out, s)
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

// groupServerIDs is every server id in a group, from the unfiltered library, so
// a group action (a subscription-wide ping) covers filtered-out members too.
func (m Model) groupServerIDs(key string) []string {
	var ids []string
	for i := range m.servers {
		if groupKeyOf(m.servers[i]) == key {
			ids = append(ids, m.servers[i].ID)
		}
	}
	return ids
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
// columns spend forty-two of it (caret, protocol, transport, latency, state and
// their gaps), so below this the name would be squeezed to nothing; the screen
// falls back to a single full-width table where the arrows step subscriptions.
const minServerTable = 52

// serverColW is the right-pane column widths, in the order they are drawn.
type serverColW struct{ name, proto, trans, lat, state int }

// maxServerName caps the name column. Past it a wide terminal would spend its
// whole surplus on trailing blanks inside the name cell and push protocol,
// transport, latency and state out to the far right, away from the row they
// describe.
const maxServerName = 44

// serverCols is the right-pane column widths at table width w. The four fixed
// columns keep their sizes; the name takes what is left, capped at
// maxServerName and shrunk to the widest name in the group so a subscription of
// short names draws a tight table. The width is measured over the group before
// the filter, so typing in the filter does not move the columns under the eye.
func (m Model) serverCols(w int) serverColW {
	c := serverColW{proto: 9, trans: 9, lat: 7, state: 7}
	// caret+space (2), then the name, then four columns each after a two-space gap.
	fixed := 2 + 2 + c.proto + 2 + c.trans + 2 + c.lat + 2 + c.state
	c.name = w - fixed
	if c.name > maxServerName {
		c.name = maxServerName
	}
	if widest := m.widestServerName(); widest < c.name {
		c.name = widest
	}
	if c.name < 6 {
		c.name = 6
	}
	return c
}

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
// padded, then the count, to exactly innerW.
func (m Model) subCell(e subEntry, innerW int) string {
	cnt := "(" + itoaRich(e.count) + ")"
	nameW := innerW - present.Width(cnt) - 1
	if nameW < 3 {
		nameW = 3
	}
	return padCol(present.Line(e.name), nameW, false) + " " + padCol(cnt, innerW-nameW-1, true)
}

// serverHeaderFlat is the right-pane column header, name first.
func (m Model) serverHeaderFlat(c serverColW) string {
	return "  " + padCol(m.colHead("tui.col.name"), c.name, false) + "  " +
		padCol(m.colHead("tui.col.protocol"), c.proto, false) + "  " +
		padCol(m.colHead("tui.col.transport"), c.trans, false) + "  " +
		padCol(m.colHead("tui.col.latency"), c.lat, true) + "  " +
		padCol(m.colHead("tui.col.state"), c.state, false)
}

// serverRowFlat is one right-pane server row, name first.
func (m Model) serverRowFlat(focus bool, s app.ServerSummary, c serverColW) string {
	return caret(focus) + nameColumn(s.Name, c.name) + "  " +
		padCol(shortProto(s.Protocol), c.proto, false) + "  " +
		padCol(shortTransport(s.Transport), c.trans, false) + "  " +
		padCol(m.latencyCell(s.ID), c.lat, true) + "  " +
		padCol(stateWord(m.serverState(s)), c.state, false)
}

// serversMasterFlat is the flat servers screen: the two panes side by side on a
// wide terminal, a single full-width table with a subscription header below the
// split threshold. It returns exactly n lines, each w wide.
func (m Model) serversMasterFlat(w, n int) []string {
	subs := m.subscriptions()
	if len(subs) == 0 {
		return fit(m.emptyFlat(w, m.emptyServers()), n, w)
	}
	subsW := m.subsPaneWidth(subs, w)
	if w < subsW+3+minServerTable {
		return m.serversTableFlat(w, n)
	}
	rightW := w - subsW - 3
	left := m.subPaneFlat(subs, subsW, n)
	right := m.serversTableFlat(rightW, n)
	sep := " " + m.glyphs.VLine() + " "
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = left[i] + sep + right[i]
	}
	return out
}

// subPaneFlat is the left pane's lines, fit to width and height.
func (m Model) subPaneFlat(subs []subEntry, w, n int) []string {
	lines := []string{"  " + padCol(m.colHead("tui.subs.title"), w-2, false)}
	page := n - 1
	start, end := windowAround(m.subCursor, len(subs), page)
	for i := start; i < end; i++ {
		lines = append(lines, caret(i == m.subCursor && m.pane == paneSubs)+m.subCell(subs[i], w-2))
	}
	return fit(lines, n, w)
}

// serversTableFlat is the right pane's server table (the column header then the
// windowed rows), fit to width and height.
func (m Model) serversTableFlat(w, n int) []string {
	ss := m.subServers()
	c := m.serverCols(w)
	if len(ss) == 0 {
		return fit(append([]string{m.serverHeaderFlat(c)}, m.emptyFlat(w, m.emptyGroupState())...), n, w)
	}
	lines := []string{m.serverHeaderFlat(c)}
	start, end := m.listWindow(len(ss))
	for i := start; i < end; i++ {
		lines = append(lines, m.serverRowFlat(i == m.cursor, ss[i], c))
	}
	return fit(lines, n, w)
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

// richServersMaster is the rich servers screen: the coloured two-pane split, or
// a single full-width table on a narrow terminal.
func (m Model) richServersMaster(w, h int) []string {
	rs := m.rs
	subs := m.subscriptions()
	if len(subs) == 0 {
		return padRichLines(m.emptyRich(w, m.emptyServers()), w, h)
	}
	subsW := m.subsPaneWidth(subs, w)
	if w < subsW+3+minServerTable {
		return m.richServersTable(w, h, true)
	}
	rightW := w - subsW - 3
	left := m.richSubPane(subs, subsW, h)
	right := m.richServersTable(rightW, h, m.pane == paneServers)
	sep := rs.divider.Render(" │ ")
	out := make([]string, h)
	for i := 0; i < h; i++ {
		out[i] = left[i] + sep + right[i]
	}
	return out
}

// richSubPane is the left pane, coloured: the pane title dim, the focused row on
// the selection background, the selected-but-unfocused row accented so the right
// pane's subject stays visible when focus is on the servers.
func (m Model) richSubPane(subs []subEntry, w, h int) []string {
	rs := m.rs
	lines := []string{rs.dim.Render("  " + padCol(m.colHead("tui.subs.title"), w-2, false))}
	page := h - 1
	start, end := windowAround(m.subCursor, len(subs), page)
	for i := start; i < end; i++ {
		cell := m.subCell(subs[i], w-2)
		switch {
		case i == m.subCursor && m.pane == paneSubs:
			lines = append(lines, rs.rowSel.Render(rs.title.Render("▸ "+cell)))
		case i == m.subCursor:
			lines = append(lines, rs.brand.Render("  "+cell))
		default:
			lines = append(lines, rs.text.Render("  "+cell))
		}
	}
	return padRichLines(lines, w, h)
}

// richServersTable is the right pane, coloured: the header dim, the focused row
// (when focusRight) on the selection background, the rest with coloured latency
// and state cells.
func (m Model) richServersTable(w, h int, focusRight bool) []string {
	rs := m.rs
	ss := m.subServers()
	c := m.serverCols(w)
	head := rs.dim.Render(m.serverHeaderFlat(c))
	if len(ss) == 0 {
		return padRichLines(append([]string{head}, m.emptyRich(w, m.emptyGroupState())...), w, h)
	}
	lines := []string{head}
	start, end := m.listWindow(len(ss))
	for i := start; i < end; i++ {
		s := ss[i]
		if focusRight && i == m.cursor {
			plain := m.serverRowFlat(true, s, c)
			plain = "▸" + plain[1:] // same width; the colour is the emphasis
			lines = append(lines, rs.rowSel.Render(rs.title.Render(plain)))
			continue
		}
		row := "  " + rs.text.Render(nameColumn(s.Name, c.name)) + "  " +
			rs.dim.Render(padCol(shortProto(s.Protocol), c.proto, false)) + "  " +
			rs.dim.Render(padCol(shortTransport(s.Transport), c.trans, false)) + "  " +
			m.richLatCell(s.ID, c.lat) + "  " + m.richStateCell(s, c.state)
		lines = append(lines, row)
	}
	return padRichLines(lines, w, h)
}

// serversWide reports whether the servers screen shows both panes at the current
// width, so navigation and the mouse know a left pane is present.
func (m Model) serversWide() int {
	if m.rich {
		return m.rw() - 4
	}
	return m.width
}
