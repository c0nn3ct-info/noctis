package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/present"
)

// draw lays the model out into a full frame. The five zones of §5.2 — context,
// work area, secondary info, system state, actions — are composed, not scaled:
// when the terminal is too small for them, a few lines ask for more room rather
// than drawing a broken layout. An open field's cursor is a marker in the text,
// which View turns into the terminal's own.
func (m Model) draw() string {
	if m.glyphs.ASCII() {
		return asciiMarks.Replace(m.drawn())
	}
	return m.drawn()
}

// drawn is the frame before the marks a plain-ASCII screen leaves out.
func (m Model) drawn() string {
	if m.tooSmallFrame() {
		return m.tooSmall()
	}
	if m.themeProbing && richFor(m.withTheme("dark").profile) {
		// The terminal has been asked what its background is and has a quarter of
		// a second to say. Whatever it answers is drawn in full colour, so a flat
		// frame meanwhile would be a different interface flashing past; an empty
		// one is only a program starting.
		return ""
	}
	if m.rich {
		return m.renderRich()
	}
	if overlay := m.flatOverlay(); overlay != "" {
		return overlay
	}
	return strings.Join(m.frameLines(), "\n")
}

// flatOverlay is the open layer as the flat path draws it, the whole frame, or ""
// when none is open. A mode-3 fault is above every other, and so is a
// confirmation it raised (tun.go).
func (m Model) flatOverlay() string {
	switch {
	case m.tunModal() && m.confirm == confirmNone:
		return m.renderTUN()
	case m.tunModal():
		return m.renderConfirm()
	case m.showDetail:
		return m.renderDetail()
	case m.showHelp:
		return m.renderHelp()
	case m.confirm != confirmNone:
		return m.renderConfirm()
	case m.editing:
		return m.renderEdit()
	case m.adding:
		return m.renderAdd()
	case m.renaming:
		return m.renderRename()
	case m.ruleForm.open:
		return m.renderRule()
	case m.picking:
		return m.renderReach()
	case m.palette:
		return m.renderPalette()
	}
	return ""
}

// frameLines is the flat frame as a slice of exactly height lines: the header,
// a rule, the work area, a rule, the footer. render has already ruled out a
// height below minHeight, so the work area is always at least a few lines.
func (m Model) frameLines() []string {
	out := make([]string, 0, m.height)
	out = append(out, m.header(), m.rule())
	out = append(out, m.body(m.width, m.height-m.chromeRows())...)
	out = append(out, m.messageRule())
	return append(out, m.footer()...)
}

// tallEnough is the height at which the frame affords two footer lines — the
// system-state line and the actions line as separate zones (§5.9).
const tallEnough = 24

// footerRows is how many lines the footer takes. The rich frame carries its state
// in the header, so its footer is the keybar alone, and so is the flat one's
// where the connection card says the state. Elsewhere the flat frame shows both
// zones when the terminal is tall enough and collapses to the actions line below
// that, the first rung of the degradation ladder (§5.9).
func (m Model) footerRows() int {
	if m.rich || m.height < tallEnough || m.cardLines() > 0 {
		return 1
	}
	return 2
}

// chromeRows is the number of lines the frame spends on everything but the work
// area: the header, the two rules and the footer, and the tab strip on the rich
// path. It depends on the frame and the screen and on nothing else: a message or
// a failed connection must not move the list under the reader.
func (m Model) chromeRows() int {
	if m.rich {
		return 5
	}
	return 3 + m.footerRows()
}

// keybarRow is the screen row the hints are drawn on.
func (m Model) keybarRow() int { return m.height - 1 }

// aboveList is the rows of the work area over the first row of the screen's list.
func (m Model) aboveList() int {
	switch m.screen {
	case ScreenServers:
		return m.cardRows() + 2 // the line about the group, the captions
	case ScreenRoutes:
		return routingRows + 1
	}
	return 1 // the captions
}

// frameW is the width the frame is drawn in.
func (m Model) frameW() int {
	if m.rich {
		return m.rw()
	}
	return m.width
}

// footer is the system-state and actions zones: two lines when the frame can
// afford them, one when it cannot. Collapsed, the two merge — the actions line
// leads with the state (see footerLead) and the hints take what is left.
func (m Model) footer() []string {
	lines := []string{m.actionsLine()}
	if m.footerRows() == 2 {
		lines = []string{m.statusLine(), m.actionsLine()}
	}
	if _, rest := m.messageParts(); rest != "" {
		_, style := m.message()
		lines[0] = style.Render(m.pad("  " + rest))
	}
	return lines
}

// header is the context zone: the product on the left, the screen tabs on the
// right. The state is not here: the card says it on the servers screen and the
// footer on the others, and one place for it is a place the reader learns.
func (m Model) header() string {
	spans := m.tabSpans()
	first := spans[0].x
	var b strings.Builder
	name := " noctis"
	if present.Width(name) >= first {
		name = "" // a cut name says less than the tabs it would crowd
	}
	b.WriteString(padCol(name, first, false))
	x := first
	for _, s := range spans {
		b.WriteString(strings.Repeat(" ", maxInt(0, s.x-x)) + s.text)
		x = s.x + s.w
	}
	return m.th.title.Render(m.pad(b.String()))
}

// headerStatus is the connection in its long form, for the one line with the room
// for it: the state, how far it reaches, and the address a program needs.
func (m Model) headerStatus() string {
	s := m.compactStatus()
	if m.conn != nil && !m.stopping && m.tunStatus() == "" && m.connMeta.Mode != 3 && len(m.connMeta.Endpoints) > 0 {
		s += " · " + m.firstEndpoint()
	}
	return s
}

// tabSpan is one screen's tab as laid out: what it says and where. The renderer
// and the mouse both read it, so a click lands on the tab that is drawn there.
type tabSpan struct {
	screen Screen
	text   string
	x, w   int
}

// tabSpans lays the tabs out in the frame. The rich strip gives each a column of
// air on both sides, so switching screens moves nothing; a narrower frame gives
// that up first, and then the names of the screens that are not shown — a digit
// is still the key that opens one.
func (m Model) tabSpans() []tabSpan {
	avail := m.frameW()
	for _, form := range []struct{ air, names bool }{{true, true}, {false, true}, {false, false}} {
		if form.air && !m.rich {
			continue
		}
		spans, end := m.layTabs(form.air, form.names)
		if end < avail || !form.names {
			if !m.rich {
				// The flat tabs share their line with the state and stand at its
				// right end.
				for i := range spans {
					spans[i].x += maxInt(1, avail-end)
				}
			}
			return spans
		}
	}
	return nil
}

// layTabs places the tabs from the left, and returns the column after the last.
func (m Model) layTabs(air, names bool) ([]tabSpan, int) {
	spans := make([]tabSpan, 0, screenCount)
	x := 0
	if m.rich {
		x = 1
	}
	for s := ScreenServers; s <= screenCount; s++ {
		text := numLabel(int(s))
		if names || s == m.screen {
			text += " " + m.cat.T(screenKey(s))
		}
		switch {
		case s == m.screen && !m.rich:
			text = "[" + text + "]" // the mark that survives with no colour
		case s == m.screen, air:
			text = " " + text + " "
		}
		w := present.Width(text)
		spans = append(spans, tabSpan{s, text, x, w})
		x += w + 1
	}
	return spans, x
}

func numLabel(n int) string {
	return string(rune('0' + n))
}

// rule is a full-width horizontal line.
func (m Model) rule() string {
	return m.th.rule.Render(strings.Repeat(m.glyphs.HLine(), m.width))
}

// messageRule is the rule over the keybar, which is also where the interface
// speaks: what an action came to, or what is still under way. The line is always
// there, so a message has a place without anything making room for it.
func (m Model) messageRule() string {
	w := m.frameW()
	line := m.th.rule.Render
	if m.rich {
		line = m.rs.divider.Render
	}
	_, style := m.message()
	text, _ := m.messageParts()
	if text == "" {
		return line(strings.Repeat(m.glyphs.HLine(), w))
	}
	rest := w - present.Width(text) - 3
	return line(m.glyphs.HLine()) + " " + style.Render(text) + " " + line(strings.Repeat(m.glyphs.HLine(), rest))
}

// messageParts is the message as it is drawn: the part on the rule and, for one
// that is longer than it, the rest on the line below. That line is lent until the
// next key, which ends the message: a reason that stops halfway is not a reason,
// and the frame has no other row to give. What the interface says of work under
// way stays for as long as the work does, and so does a fault's layer, whose keys
// are the way out of it; both keep to the rule.
func (m Model) messageParts() (string, string) {
	text, _ := m.message()
	w := m.frameW() - 4
	if present.Width(text) <= w {
		return text, ""
	}
	lines := wrapWidth(text, w)
	if m.flash == "" || m.filtering || m.tunModal() || len(lines) < 2 {
		return truncEllipsis(text, w), ""
	}
	return lines[0], truncEllipsis(strings.Join(lines[1:], " "), w)
}

// message is what the interface has to say now and the style it says it in.
func (m Model) message() (string, lipgloss.Style) {
	switch {
	case m.flash != "" && m.flashErr:
		if m.rich {
			return m.flash, m.rs.red
		}
		return m.flash, m.th.bad
	case m.flash != "":
		if m.rich {
			return m.flash, m.rs.green
		}
		return m.flash, m.th.ok
	case m.rich:
		return m.busyNote(), m.rs.yellow
	}
	return m.busyNote(), m.th.muted
}

// body is the work area for the current screen, exactly n lines of w columns.
func (m Model) body(w, n int) []string {
	switch m.screen {
	case ScreenServers:
		return m.serversBody(w, n)
	case ScreenRoutes:
		if m.rulesOn() {
			return m.rulesBody(w, n)
		}
		top := padLines(m.routingLines(w), w, routingRows)
		return append(top, m.listAndDetail(w, n-routingRows)...)
	}
	return m.listAndDetail(w, n)
}

// listAndDetail is a screen's own lines, with the panel about the focused row
// beside them on a frame wide enough for both (§5.2). A screen with no rows has
// nothing to detail and keeps the whole width.
func (m Model) listAndDetail(w, n int) []string {
	if !hasDetail(m.screen) || m.frameW() < splitAt || m.rowCount() == 0 {
		return padLines(m.screenLines(w, n), w, n)
	}
	leftW := w - detailWidth - 3
	left := padLines(m.screenLines(leftW, n), leftW, n)
	right := padLines(m.styleDetail(m.capRows(m.detailForScreen(detailWidth), n)), detailWidth, n)
	sep := " " + m.glyphs.VLine() + " "
	if m.rich {
		sep = m.rs.divider.Render(sep)
	}
	out := make([]string, n)
	for i := range out {
		out[i] = left[i] + sep + right[i]
	}
	return out
}

// screenLines is the current screen's work area at the given width; the height n
// is only needed by the log, which follows its tail, and the form, whose divider
// runs the whole way down.
func (m Model) screenLines(w, n int) []string {
	switch m.screen {
	case ScreenRoutes:
		return m.routesBody(w)
	case ScreenTraffic:
		return m.trafficBody(w, n)
	case ScreenLog:
		return m.logBody(w, n)
	case ScreenTunnels:
		return m.tunnelsBody(w)
	case ScreenSettings:
		return m.settingsBody(w, n)
	}
	return nil
}

// detailForScreen is the right-hand panel for a list screen: the focused routing
// profile or session. The servers screen has its own master-detail layout.
func (m Model) detailForScreen(w int) []string {
	switch m.screen {
	case ScreenRoutes:
		return m.routesDetail(w)
	case ScreenTunnels:
		return m.tunnelsDetail(w)
	}
	return nil
}

// styleDetail colours a detail block: the first line, the name, bright, the rest
// dim.
func (m Model) styleDetail(lines []string) []string {
	out := make([]string, len(lines))
	for i, ln := range lines {
		t := toneDim
		if i == 0 {
			t = toneStrong
		}
		out[i] = m.paint(t, ln)
	}
	return out
}

// splitAt and detailWidth set when and how wide the detail panel is.
const (
	detailWidth = 28
	splitAt     = minWidth + detailWidth + 3
)

// hasCursor reports whether a screen shows a moving cursor over a list.
func hasCursor(s Screen) bool {
	// Settings is a form: it draws its own focus in two panes, so the generic
	// one-row-highlight does not apply to it.
	return s == ScreenServers || s == ScreenRoutes || s == ScreenTunnels
}

// hasDetail reports whether a screen splits into a list and a detail panel on a
// wide terminal. The servers screen has its own master-detail layout, not this
// generic split; Settings has a cursor but no side panel.
func hasDetail(s Screen) bool {
	return s == ScreenRoutes || s == ScreenTunnels
}

// hasDetailRow reports whether the cursor is on a row whose details `o` can open
// — a server (not a group header), a routing profile or a session.
func (m Model) hasDetailRow() bool {
	switch m.screen {
	case ScreenServers:
		_, ok := m.focusedServer()
		return ok
	case ScreenRoutes:
		_, ok := m.focusedProfile()
		return ok && !m.rulesOn()
	case ScreenTunnels:
		_, ok := m.focusedSession()
		return ok
	}
	return false
}

// statusLine is the system-state zone.
func (m Model) statusLine() string {
	s := " " + m.headerStatus()
	if m.tunRecovering() {
		// The status line has the room the header does not: the whole sentence,
		// and why the last attempt to get back failed, when one did.
		s = " " + m.cat.T("tui.tun.recovering")
		if m.tunDetail != "" {
			s += " · " + m.tunDetail
		}
	}
	if m.tunWarn != "" {
		// Up, but the broker went on without something: why lookups by name
		// may fail is here, in the one place with the room for a sentence.
		s += " · " + m.tunWarn
	}
	return m.th.muted.Render(m.pad(truncEllipsis(s, m.width)))
}

// actionsLine is the available-actions zone: the keys that do something here,
// or the filter query while one is being typed or held.
func (m Model) actionsLine() string {
	if m.filtering {
		// Typing a filter takes the whole bar: the query is what the keyboard is
		// doing, and the two keys that end it are the only ones that apply.
		hint := m.keyName(m.cat.T("tui.filter.hint"))
		return m.th.muted.Render(m.pad(" / " + m.filterInput.view(m.width-present.Width(hint)-6) + "  " + hint))
	}
	lead, hints, trailer := m.footerLayout()
	parts := make([]string, 0, len(hints))
	for _, h := range hints {
		parts = append(parts, h.text())
	}
	line := " " + lead + strings.Join(parts, "  ")
	if trailer != "" {
		if gap := m.width - present.Width(line) - present.Width(trailer) - 1; gap > 0 {
			line += strings.Repeat(" ", gap) + trailer
		}
	}
	return m.th.muted.Render(m.pad(line))
}

// footerTrailer is the cursor's place in the list, right-aligned on the keybar.
// It is reserved before the hints are laid out, so a long hint set loses its
// tail rather than the counter — where you are in a list is not a hint.
func (m Model) footerTrailer() string {
	at, n := m.cursor, 0
	switch {
	case m.screen == ScreenSettings:
		// The form counts fields in the focused section, and says so only while
		// the fields have focus — in the sidebar the number would be about a
		// pane the cursor is not in.
		if m.setPane == paneFields {
			n = len(m.settingsFields())
			at = clamp(m.setField, 0, maxInt(0, n-1))
		}
	case m.screen == ScreenServers && !m.onServersPane():
		at, n = m.subCursor, len(m.subscriptions())
	case hasCursor(m.screen):
		n = m.rowCount()
	}
	if n == 0 {
		return ""
	}
	return itoaRich(at+1) + "/" + itoaRich(n)
}

// footerLayout is the keybar as it is actually drawn: whatever text comes before
// the hints, the hints that fit, and the counter. Both the renderer and the mouse
// read it, so a click presses the hint that is on the screen rather than one the
// width dropped (§5.4: every mouse action is a key).
func (m Model) footerLayout() (string, []hint, string) {
	if m.tunModal() {
		// The backdrop's hints would offer keys the fault's layer holds; the bar
		// says the layer's own instead.
		return "", m.tunHints(), ""
	}
	if _, rest := m.messageParts(); rest != "" && m.footerRows() == 1 {
		return "", nil, "" // the bar is lent to the message
	}
	avail := m.frameW() - 2 // a space at each end
	lead := m.footerLead()
	avail -= present.Width(lead)
	trailer := m.footerTrailer()
	if trailer != "" {
		avail -= present.Width(trailer) + 2
	}
	return lead, fitHints(m.hints(), m.pinnedHints(), avail), trailer
}

// footerLead is what the collapsed footer carries before its hints. The two
// zones have merged, so the state comes with it: degradation may drop hints, it
// may not drop how far a connect would reach or an error that has not been dealt
// with (§5.8, §5.9).
func (m Model) footerLead() string {
	var parts []string
	if m.footerRows() == 1 && !m.rich && m.cardLines() == 0 {
		// The hints that are always there keep their room, and so does the first of
		// the screen's own: a long reason or server name is what gives way.
		room := m.width - hintsWidth(m.pinnedHints()) - 4
		if own := m.hints(); len(own) > 0 {
			room -= hintsWidth(own[:1]) + 2
		}
		parts = append(parts, fitText(room, m.statusForms()...))
	}
	// A held filter is a chip, not a takeover: it says what is narrowing the
	// list and leaves the hints where they were.
	if m.filter != "" && !m.filtering && m.screen == ScreenServers {
		parts = append(parts, m.cat.T("tui.filter.active", "query", truncEllipsis(present.Line(m.filter), 20)))
	}
	// The form's draft state belongs beside the key that commits it.
	if m.screen == ScreenSettings && m.settingsDirty() {
		parts = append(parts, m.cardMark(false)+" "+m.cat.T("tui.settings.unsaved"))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " · ") + "  "
}

// tunStatus is a mode-3 session's state when its capture is not simply up, in
// the short form both headers use, or "". The server name leads, so a narrow
// header cuts the state's tail and never the name; none of them says the
// machine is captured, since in none of them is it captured as it should be.
func (m Model) tunStatus() string {
	server := present.Line(m.connMeta.Server)
	switch {
	case m.tunBlocked():
		return m.cat.T("tui.hdr.blocked", "server", server)
	case m.tunEnded():
		return m.cat.T("tui.hdr.ended", "server", server)
	case m.tunRecovering():
		return m.cat.T("tui.hdr.recovering", "server", server)
	}
	return ""
}

// compactStatus is the connection in a phrase, for the screens without the card
// and the frames too short for it. The words are the card's own title, so the
// same state is never worded two ways.
func (m Model) compactStatus() string { return m.statusForms()[0] }

// statusForms is compactStatus in as many lengths as it has, longest first: how
// long it has lasted goes before how far it reaches, and that before the server.
func (m Model) statusForms() []string {
	if s := m.tunStatus(); s != "" {
		return []string{s}
	}
	c := m.connCard()
	switch {
	case m.connecting, m.stopping:
		return []string{c.full(), c.title}
	case m.conn != nil:
		reach := " · " + m.reachName(m.connMeta.Mode)
		return []string{c.full() + reach, c.title + reach, c.title}
	case m.connErr != "":
		return []string{c.title + ": " + m.connErr}
	case m.held != heldNone:
		return []string{c.title}
	}
	return []string{c.title + " · " + m.reachName(m.mode), c.title}
}

// tooSmall is the whole frame when the terminal cannot hold the layout. A
// pending confirmation takes the line: below the minimum the question has to be
// a short linear prompt, because a modal nobody can see would still be holding
// the keyboard (§5.9).
func (m Model) tooSmall() string {
	if m.confirm != confirmNone {
		// The answer is the part that must survive: a question with no visible
		// choice is a keyboard that has stopped responding. The buttons get
		// their columns first, and the question takes what is left.
		hint := m.buttonRowFlat(m.buttons())
		if m.width <= 0 {
			return m.confirmQuestion() + " " + hint
		}
		q := present.TruncateWidth(m.confirmQuestion(), m.width-present.Width(hint)-1)
		return present.TruncateWidth(strings.TrimSpace(q+" "+hint), m.width)
	}
	if m.width <= 0 || m.height <= 0 {
		// Nothing has a size yet: hold the output rather than draw into a frame
		// that does not exist. The state is untouched (§5.9).
		return ""
	}
	// The replacement screen says the same four things aria2t's does: what is
	// wrong, what is needed, what there is, and what can still be done. A mode-3
	// fault takes the first line, since it is what is wrong with the machine,
	// and its keys are the ones that act here.
	if m.tunModal() {
		return m.tooSmallLines([]string{
			m.tunSmall(), "",
			m.cat.T("tui.tooSmall.required", "w", minWidth, "h", minHeight),
			m.cat.T("tui.tooSmall.current", "w", m.width, "h", m.height),
		})
	}
	return m.tooSmallLines([]string{
		m.cat.T("tui.tooSmall.title"),
		"",
		m.cat.T("tui.tooSmall.required", "w", minWidth, "h", minHeight),
		m.cat.T("tui.tooSmall.current", "w", m.width, "h", m.height),
		"",
		m.cat.T("tui.tooSmall.resize"),
		m.cat.T("tui.tooSmall.keys"),
	})
}

// tooSmallLines fits the replacement screen's lines to the frame.
func (m Model) tooSmallLines(lines []string) string {
	if len(lines) > m.height {
		lines = lines[:m.height]
	}
	for len(lines) < m.height {
		lines = append(lines, "")
	}
	for i := range lines {
		lines[i] = m.pad(lines[i])
	}
	return strings.Join(lines, "\n")
}

// tooSmallFrame reports whether the terminal cannot hold the layout.
func (m Model) tooSmallFrame() bool { return m.width < minWidth || m.height < minHeight }

// pad truncates to width and right-pads with spaces to exactly width.
func (m Model) pad(s string) string {
	s = present.TruncateWidth(s, m.width)
	if w := present.Width(s); w < m.width {
		s += strings.Repeat(" ", m.width-w)
	}
	return s
}

// fit makes lines exactly n entries, each padded to width: extra lines are
// dropped, missing lines are blank.
func fit(lines []string, n, width int) []string {
	out := make([]string, n)
	for i := 0; i < n; i++ {
		s := ""
		if i < len(lines) {
			s = lines[i]
		}
		out[i] = padCol(s, width, false)
	}
	return out
}

// padLines makes lines exactly h entries, each exactly w wide, counting glyphs
// and not escape bytes. Padding here rather than trusting the builders means a row
// that a terminal draws a little wide (emoji and flags vary by terminal) has slack
// at its end instead of wrapping.
func padLines(lines []string, w, h int) []string {
	out := make([]string, h)
	for i := range out {
		ln := ""
		if i < len(lines) {
			ln = lines[i]
		}
		if lipgloss.Width(ln) > w {
			ln = xansi.Truncate(ln, w, "")
		}
		out[i] = padRich(ln, w)
	}
	return out
}
