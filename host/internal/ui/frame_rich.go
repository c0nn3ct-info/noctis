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

// richFrame is the header, the tab strip, a rule, the work area, the rule that
// carries messages, and the keybar, each pinned to its row. The work area has a
// one-column margin on each side and NO vertical side borders: a right border
// cannot stay aligned when the terminal draws flags and emoji wider than the width
// it reports (the padding before the border is pushed with the glyphs), so it
// zig-zags row to row. Rules span the whole width and never carry a server's
// name, so they stay straight; the emoji reserve keeps a wide-drawn name from
// spilling past the frame.
func (m Model) richFrame() string {
	out := make([]string, 0, m.height)
	out = append(out, m.richHeader(), m.richTabs(),
		m.rs.divider.Render(strings.Repeat("─", m.rw())))
	for _, ln := range m.body(m.bodyWidth(), m.height-m.chromeRows()) {
		out = append(out, " "+ln+" ")
	}
	return strings.Join(append(out, m.messageRule(), m.richKeybar()), "\n")
}

// richHeader is the context zone: the brand on the left, and the connection
// beside it where the card is not on the screen to say it; the speeds on the
// right while there are any to show.
func (m Model) richHeader() string {
	rs := m.rs
	right := ""
	if m.conn != nil && m.trafOK {
		right = rs.cyan.Render("▼ "+m.rate(m.trafDownSpeed)) + " " + rs.magenta.Render("▲ "+m.rate(m.trafUpSpeed)) + " "
	}
	left := rs.brand.Render("noctis")
	if m.cardLines() == 0 {
		// The speeds keep their columns: a long reason gives way to them.
		room := m.rw() - present.Width("noctis │ ▪ ") - lipgloss.Width(right) - 2
		left += rs.faint.Render(" │ ") + rs.style(m.statusTone()).Render(m.cardMark(m.connCard().tone == toneBusy)+" "+fitText(room, m.statusForms()...))
	}
	return " " + m.spread(left, right)
}

// statusTone is the connection's tone where it stands in a line of its own.
func (m Model) statusTone() tone { return m.connCard().tone }

// richTabs is the tab strip: the current screen as a filled badge, the rest as
// plain names. The names carry no brackets: six pairs of them were a third of the
// strip and said nothing the digits do not.
func (m Model) richTabs() string {
	var b strings.Builder
	x := 0
	for _, s := range m.tabSpans() {
		b.WriteString(strings.Repeat(" ", maxInt(0, s.x-x)))
		if s.screen == m.screen {
			b.WriteString(m.rs.badge.Render(s.text))
		} else {
			b.WriteString(m.rs.tabIdle.Render(s.text))
		}
		x = s.x + s.w
	}
	return m.padRich(b.String())
}

// richKeybar is the actions zone: the keys for this screen, and the cursor
// position on the right.
func (m Model) richKeybar() string {
	rs := m.rs
	if m.filtering {
		// Typing a filter takes the whole bar.
		hint := m.keyName(m.cat.T("tui.filter.hint"))
		return " " + m.spread(rs.key.Render("/")+" "+
			rs.text.Render(m.filterInput.view(m.rw()-present.Width(hint)-6))+
			"  "+rs.dim.Render(hint), "")
	}
	if _, rest := m.messageParts(); rest != "" {
		_, style := m.message()
		return " " + m.spread(" "+style.Render(rest), "")
	}
	lead, hints, trailer := m.footerLayout()
	left := m.richHints(hints)
	if lead != "" {
		// The held filter's chip and the form's unsaved mark: state that belongs
		// beside the keys that act on it.
		style := rs.cyan
		if m.screen == ScreenSettings {
			style = rs.yellow
		}
		left = style.Render(strings.TrimRight(lead, " ")) + "  " + left
	}
	right := ""
	if trailer != "" {
		right = rs.dim.Render(trailer) + " "
	}
	return " " + m.spread(left, right)
}

// richHints renders the keybar's hints with the keys accented. Which hints are
// drawn comes from footerLayout, so the keybar and the mouse map agree.
func (m Model) richHints(hints []hint) string {
	out := make([]string, 0, len(hints))
	for _, h := range hints {
		out = append(out, m.rs.key.Render(h.key)+" "+m.rs.dim.Render(h.label))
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

// maxFormW is the width a form or a list of choices reads well at; a sentence
// across the whole of a wide terminal does not.
const maxFormW = 76

// formWidth is the width of an overlay that takes input. It depends on the frame
// alone, so the box does not change size under the text being typed.
func (m Model) formWidth() int { return minInt(m.modalWidth(), maxFormW) }

// steady holds a modal at width w whatever its lines are: the box is as wide as
// its widest line, and here that is always the first.
func steady(lines []string, w int) []string {
	if len(lines) > 0 {
		lines[0] = padRich(lines[0], w)
	}
	return lines
}

// overlayContent is the inner lines of the active overlay, styled; nil when none
// is open. Order mirrors the flat path's overlay precedence.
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
		return append(steady(m.editorLines(m.formWidth()), m.formWidth()), "", m.buttonRowRich(m.buttons()))
	case m.adding:
		return append(steady(m.addLines(m.formWidth()), m.formWidth()), "", m.buttonRowRich(m.buttons()))
	case m.picking:
		return append(m.reachLines(m.formWidth()), "", m.buttonRowRich(m.buttons()))
	case m.renaming:
		titleK, promptK, invalidK := m.renameKeys()
		lines := []string{
			rs.title.Render(m.cat.T(titleK, "name", present.Line(m.renameID))), "",
			rs.text.Render(m.cat.T(promptK)) + rs.text.Render(m.renameInput.view(m.formWidth()-present.Width(m.cat.T(promptK)))),
		}
		if m.renameErr {
			lines = append(lines, "", rs.red.Render(m.cat.T(invalidK)))
		}
		return append(steady(lines, m.formWidth()), "", m.buttonRowRich(m.buttons()))
	case m.ruleForm.open:
		return append(steady(m.ruleLines(m.formWidth()), m.formWidth()), "", m.buttonRowRich(m.buttons()))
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

// paletteContentRich is the palette overlay's content for the rich renderer.
func (m Model) paletteContentRich() []string {
	return append(m.paletteLines(m.formWidth()), "", m.buttonRowRich(m.buttons()))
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
			// A cut never splits a wide character, so either side can come out a
			// column off; the box and the row's end stay where they are.
			left = padRich(xansi.Truncate(rows[y], offX, ""), offX)
		} else {
			left = rows[y] + strings.Repeat(" ", offX-plainW)
		}
		if end := offX + lipgloss.Width(ml); end < plainW {
			right = xansi.Cut(rows[y], end, plainW)
			switch over := lipgloss.Width(right) - (plainW - end); {
			case over > 0:
				right = " " + xansi.Cut(rows[y], end+1, plainW)
			case over < 0:
				right = strings.Repeat(" ", -over) + right
			}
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
