package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/present"
)

// The rich renderer draws the Tokyo Night chrome modelled on aria2t: a header
// with the brand, the connection and the live speeds; a badge tab strip; a
// rounded-border panel over the work area; and a keybar. It runs only for the
// dark and light themes with colour and box-drawing; every other profile takes
// the flat path, so plain output stays clean.

// renderRich lays out the full rich frame, compositing an open overlay over a
// dimmed backdrop.
func (m Model) renderRich() string {
	base := m.richFrame()
	if modal := m.richModal(); modal != "" {
		return m.richComposite(base, modal)
	}
	return base
}

// emojiReserve is the columns the rich frame keeps blank on the right so a
// terminal that draws the flags and emoji in names wider than their reported
// width cannot push a row's border past the screen edge and wrap. It scales with
// the widest emoji run in the library — two columns of slack per emoji — and is
// zero when there are none, so a plain library fills the whole width. It is
// computed from the whole library, not the visible window, so the frame width
// does not jump as the list scrolls.
func (m Model) emojiReserve() int {
	if !m.rich {
		return 0
	}
	worst := 0
	for i := range m.servers {
		if n := present.EmojiSlack(m.servers[i].Name); n > worst {
			worst = n
		}
	}
	reserve := worst * 2
	if reserve > 12 {
		reserve = 12
	}
	return reserve
}

// rw is the working width of the rich frame: the terminal width less the emoji
// reserve.
func (m Model) rw() int { return m.width - m.emojiReserve() }

// richFrame is the header, tab strip, body panel and keybar, each pinned to its
// row so the panel fills the space between.
func (m Model) richFrame() string {
	var b strings.Builder
	b.WriteString(m.richHeader())
	b.WriteByte('\n')
	b.WriteString(m.richTabs())
	b.WriteByte('\n')
	b.WriteString(m.richPanel())
	b.WriteByte('\n')
	b.WriteString(m.richKeybar())
	if m.flash != "" {
		// The flash takes its own row under the keybar rather than replacing it:
		// the hints are how the reader acts next.
		style := m.rs.green
		if m.flashErr {
			style = m.rs.red
		}
		b.WriteByte('\n')
		b.WriteString(m.padRich(" " + style.Render(m.flash)))
	}
	return b.String()
}

// richHeader is the context zone: the brand and connection on the left, the live
// download/upload speeds on the right when a session runs.
func (m Model) richHeader() string {
	rs := m.rs
	left := rs.brand.Render("noctis") + rs.faint.Render(" │ ") + m.richStatus()
	// The speed pair is always drawn, at rest as well: a fixed pair of numbers
	// on the right is a reading the eye can return to, where an empty half is
	// only ambiguous — nothing running, or nothing measured?
	right := rs.cyan.Render("▼ "+fmtRate(m.trafDownSpeed)) + " " +
		rs.magenta.Render("▲ "+fmtRate(m.trafUpSpeed))
	return " " + m.spread(left, right)
}

// richStatus is the connection state with a coloured dot. The words are
// compactStatus — the same short form the collapsed flat footer leads with, so
// the two renderers cannot word the same state differently. The socks/http
// endpoint is long and lives on Log/Traffic.
func (m Model) richStatus() string {
	rs := m.rs
	style := rs.dim
	switch {
	case m.tunModal():
		style = rs.red
	case m.tunRecovering():
		// A grace window is a wait, not a fault.
		style = rs.yellow
	case m.conn != nil:
		style = rs.green
	case m.connecting:
		style = rs.yellow
	case m.connErr != "":
		style = rs.red
	}
	return style.Render("▪ " + m.compactStatus())
}

// richTabs is the badge tab strip: the current screen as a filled accent badge,
// the rest as dim chips.
func (m Model) richTabs() string {
	rs := m.rs
	parts := make([]string, 0, screenCount)
	for s := ScreenServers; s <= screenCount; s++ {
		label := numLabel(int(s)) + " " + m.cat.T(screenKey(s))
		if s == m.screen {
			parts = append(parts, rs.badge.Render(label))
		} else {
			parts = append(parts, rs.tabIdle.Render("[ "+label+" ]"))
		}
	}
	line := " " + strings.Join(parts, " ")
	if m.screen == ScreenRoutes {
		line += "  " + rs.dim.Render(m.cat.T("tui.routing.current", "mode", m.routingMode()))
	}
	return m.padRich(line)
}

// richPanel frames the work area between the tab strip and the keybar with a
// full-width rule top and bottom, and a one-column margin on each side. It does
// NOT draw vertical side borders: a right border cannot stay aligned when the
// terminal draws flags and emoji wider than the width it reports (the padding
// before the border is pushed with the glyphs), so the border zig-zags row to
// row. Rules span the whole width and never carry emoji, so they stay straight;
// the emoji reserve keeps a wide-drawn name from spilling past the frame.
func (m Model) richPanel() string {
	contentW := m.rw() - 2                // a blank column each side, no vertical borders
	contentH := m.height - m.chromeRows() // header, tabs, the two rules, the keybar
	if contentH < 1 {
		contentH = 1
	}
	rule := m.rs.divider.Render(strings.Repeat("─", m.rw()))
	var b strings.Builder
	b.WriteString(rule)
	b.WriteByte('\n')
	for _, ln := range strings.Split(m.richContent(contentW, contentH), "\n") {
		b.WriteByte(' ')
		b.WriteString(ln)
		b.WriteByte(' ')
		b.WriteByte('\n')
	}
	b.WriteString(rule)
	return b.String()
}

// richContent is the styled work area: a split of list and detail on a wide
// terminal, the list alone otherwise.
func (m Model) richContent(w, h int) string {
	// The servers screen is its own master-detail layout, coloured.
	if m.screen == ScreenServers {
		return strings.Join(m.richServersMaster(w, h), "\n")
	}
	if hasDetail(m.screen) && m.rw() >= splitAt {
		leftW := w - detailWidth - 3
		left := m.richLeft(leftW, h)
		right := m.styleDetail(fit(m.detailForScreen(detailWidth), h, detailWidth))
		sep := m.rs.divider.Render(" │ ")
		out := make([]string, h)
		for i := 0; i < h; i++ {
			out[i] = left[i] + sep + right[i]
		}
		return strings.Join(out, "\n")
	}
	return strings.Join(m.richLeft(w, h), "\n")
}

// styleRows colours a list body: the column header dim, the focused row on the
// selection background with an accent caret, the rest in the text colour.
func (m Model) styleRows(lines []string, w int) []string {
	rs := m.rs
	if !hasCursor(m.screen) || m.rowCount() == 0 {
		for i := range lines {
			lines[i] = rs.text.Render(lines[i])
		}
		return lines
	}
	row := 1 + (m.cursor - m.top)
	for i := range lines {
		switch {
		case i == 0:
			lines[i] = rs.dim.Render(lines[i]) // column header
		case i == row:
			s := lines[i]
			if strings.HasPrefix(s, ">") {
				s = "▸" + s[1:] // same width; colour comes from rowSel below
			}
			lines[i] = rs.rowSel.Render(rs.title.Render(s))
		default:
			lines[i] = rs.text.Render(lines[i])
		}
	}
	return lines
}

// styleDetail colours the side panel: the first line (the name) bright, the rest
// dim.
func (m Model) styleDetail(lines []string) []string {
	rs := m.rs
	for i := range lines {
		if i == 0 {
			lines[i] = rs.title.Render(lines[i])
		} else {
			lines[i] = rs.dim.Render(lines[i])
		}
	}
	return lines
}

// richKeybar is the actions zone: the keys for this screen, and the cursor
// position on the right.
func (m Model) richKeybar() string {
	rs := m.rs
	if m.filtering {
		// Typing a filter takes the whole bar (the tab strip keeps the chip once
		// the query is held).
		return " " + m.spread(rs.key.Render("/")+" "+
			rs.text.Render(m.cat.T("tui.filter.prompt", "query", present.Line(m.filter)))+
			"  "+rs.dim.Render(m.cat.T("tui.filter.hint")), "")
	}
	if m.tunModal() {
		// The backdrop's hints would offer keys the fault's layer holds; the
		// bar says the layer's own instead.
		return " " + m.spread(m.richActions(m.tunHints()), "")
	}
	lead, fields, trailer := m.footerLayout()
	left := m.richActions(fields)
	if lead != "" {
		// The held filter's chip and the form's unsaved mark: state that belongs
		// beside the keys that act on it. Six tab chips already fill the strip
		// above, so the keybar is where it fits.
		style := rs.cyan
		if m.screen == ScreenSettings && m.settingsDirty() {
			style = rs.yellow
		}
		left = style.Render(strings.TrimRight(lead, " ")) + "  " + left
	}
	right := ""
	if trailer != "" {
		right = rs.dim.Render(trailer)
	}
	return " " + m.spread(left, right)
}

// richActions renders the screen's action hints with the keys accented. The hint
// string is "key label  key label …"; each leading token is a key. Which hints
// are drawn comes from footerLayout, so the keybar and the mouse map agree.
func (m Model) richActions(fields []string) string {
	rs := m.rs
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		key, label, _ := strings.Cut(f, " ")
		out = append(out, rs.key.Render(key)+" "+rs.dim.Render(label))
	}
	return strings.Join(out, "  ")
}

// spread lays left and right on one line filling width, right-aligned; the gap
// is a run of spaces so the two never overlap. Widths are ANSI-aware.
func (m Model) spread(left, right string) string {
	avail := m.rw() - 1 // the caller prepends one space
	lw, rw := lipgloss.Width(left), lipgloss.Width(right)
	if lw+rw+1 > avail {
		// Not enough room for both: keep the left, truncated, and pad to width.
		left = xansi.Truncate(left, avail, "")
		return left + strings.Repeat(" ", avail-lipgloss.Width(left))
	}
	return left + strings.Repeat(" ", avail-lw-rw) + right
}

// padRich truncates to width and right-pads to exactly width, ANSI-aware.
func (m Model) padRich(s string) string {
	if w := lipgloss.Width(s); w < m.rw() {
		return s + strings.Repeat(" ", m.rw()-w)
	}
	return xansi.Truncate(s, m.rw(), "")
}

// itoaRich is a small non-negative int to string, avoiding a strconv import here.
func itoaRich(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// richModal boxes the active overlay's content in the accent border, or returns
// "" when no overlay is open.
func (m Model) richModal() string {
	content := m.overlayContent()
	if content == nil {
		return ""
	}
	maxW := m.modalWidth()
	for i, ln := range content {
		if lipgloss.Width(ln) > maxW {
			content[i] = xansi.Truncate(ln, maxW, "")
		}
	}
	if m.destructive() {
		return m.rs.modalBad.Render(strings.Join(content, "\n"))
	}
	return m.rs.modal.Render(strings.Join(content, "\n"))
}

// modalWidth is the widest line the rich modal draws before it truncates. An
// overlay that wraps its own text asks for this first, so it wraps where the
// modal would otherwise cut.
func (m Model) modalWidth() int {
	if w := m.rw() - 8; w >= 8 {
		return w
	}
	return 8
}

// overlayContent is the inner lines of the active overlay, styled; nil when none
// is open. Order mirrors the flat render()'s overlay precedence.
func (m Model) overlayContent() []string {
	rs := m.rs
	switch {
	case m.tunModal():
		// A mode-3 fault is above every other layer, and so is a confirmation
		// it raised (tun.go).
		if m.confirm != confirmNone {
			return m.confirmContentRich()
		}
		return m.tunContentRich()
	case m.showDetail:
		var body []string
		switch m.screen {
		case ScreenServers:
			body = m.serverDetailFull()
		case ScreenRoutes:
			body = m.routesDetail(detailWidth)
		case ScreenTunnels:
			body = m.tunnelsDetail(detailWidth)
		}
		return m.styleDetail(body)
	case m.showHelp:
		return m.helpContentRich()
	case m.confirm != confirmNone:
		return m.confirmContentRich()
	case m.editing:
		return append(m.editorLines(m.modalWidth(), &rs), "", m.buttonRowRich(m.buttons()))
	case m.adding:
		title, prompt := m.addLabels()
		lines := []string{
			rs.title.Render(title), "",
			rs.text.Render(prompt) + rs.text.Render(m.addInput.view(m.modalWidth()-present.Width(prompt)-2, func(v string) string { return rs.key.Render(v) })),
			"",
		}
		note := rs.dim
		if m.addErr {
			note = rs.red
		}
		for _, ln := range m.addNote(m.modalWidth()) {
			lines = append(lines, note.Render(ln))
		}
		return append(lines, "", m.buttonRowRich(m.buttons()))
	case m.renaming:
		titleK, promptK, invalidK := m.renameKeys()
		lines := []string{
			rs.title.Render(m.cat.T(titleK, "name", present.Line(m.renameID))), "",
			rs.text.Render(m.cat.T(promptK)) + rs.text.Render(m.renameInput.view(m.modalWidth()-14, func(v string) string { return rs.key.Render(v) })),
		}
		if m.renameErr {
			lines = append(lines, "", rs.red.Render(m.cat.T(invalidK)))
		}
		return append(lines, "", m.buttonRowRich(m.buttons()))
	case m.palette:
		return m.paletteContentRich()
	}
	return nil
}

// confirmContentRich is a confirmation inside the rich modal: the title, the
// question wrapped to the modal, the buttons.
func (m Model) confirmContentRich() []string {
	rs := m.rs
	lines := []string{rs.title.Render(m.cat.T("tui.confirm.title")), ""}
	for _, ln := range wrapWidth(m.confirmQuestion(), m.modalWidth()) {
		lines = append(lines, rs.text.Render(ln))
	}
	return append(lines, "", m.buttonRowRich(m.buttons()))
}

// paletteContentRich is the palette overlay's content for the rich renderer: the
// query, then the matching actions with the cursor row on the selection colour.
func (m Model) paletteContentRich() []string {
	rs := m.rs
	lines := []string{
		rs.title.Render(m.cat.T("tui.pal.title")),
		rs.text.Render(m.cat.T("tui.pal.prompt")) + rs.text.Render(m.paletteInput.view(m.modalWidth()-6, func(v string) string { return rs.key.Render(v) })),
		"",
	}
	entries := m.paletteFiltered()
	if len(entries) == 0 {
		lines = append(lines, rs.dim.Render(m.cat.T("tui.pal.none")))
	}
	start, win := m.paletteWindow(entries)
	for i, e := range win {
		name := padCol(m.cat.T(e.nameKey), paletteNameW, false)
		if start+i == m.paletteCursor {
			lines = append(lines, rs.rowSel.Render(rs.title.Render("▸ "+name)+rs.key.Render(keyGlyph(e.key))))
		} else {
			lines = append(lines, rs.text.Render("  "+name)+rs.key.Render(keyGlyph(e.key)))
		}
	}
	return append(lines, "", m.buttonRowRich(m.buttons()))
}

// richComposite dims the base frame and lays the modal box over its centre, the
// design's modal-over-dimmed-backdrop (modelled on aria2t's composite).
func (m Model) richComposite(base, modal string) string {
	rs := m.rs
	baseLines := strings.Split(base, "\n")
	modalLines := strings.Split(modal, "\n")
	mw := lipgloss.Width(modal)
	offX := (m.rw() - mw) / 2
	if offX < 0 {
		offX = 0
	}
	offY := (m.height - len(modalLines)) / 2
	if offY < 0 {
		offY = 0
	}
	rows := make([]string, m.height)
	for y := 0; y < m.height; y++ {
		line := ""
		if y < len(baseLines) {
			line = xansi.Strip(baseLines[y])
		}
		if lipgloss.Width(line) > m.rw() {
			line = xansi.Truncate(line, m.rw(), "")
		}
		rows[y] = line
	}
	for i, ml := range modalLines {
		y := offY + i
		if y < 0 || y >= m.height {
			continue
		}
		plainW := lipgloss.Width(rows[y])
		var left, right string
		if offX <= plainW {
			left = xansi.Cut(rows[y], 0, offX)
		} else {
			left = rows[y] + strings.Repeat(" ", offX-plainW)
		}
		if end := offX + lipgloss.Width(ml); end < plainW {
			right = xansi.Cut(rows[y], end, plainW)
		}
		rows[y] = rs.faint.Render(left) + ml + rs.faint.Render(right)
	}
	for y := range rows {
		if offY <= y && y < offY+len(modalLines) {
			continue
		}
		rows[y] = rs.faint.Render(rows[y])
	}
	return strings.Join(rows, "\n")
}
