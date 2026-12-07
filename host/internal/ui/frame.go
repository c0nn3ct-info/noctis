package ui

import (
	"strings"

	"noctis/internal/present"
)

// render lays the model out into a full frame. The five zones of §5.2 —
// context, work area, secondary info, system state, actions — are composed, not
// scaled: when the terminal is too small for them, a single line asks for more
// room rather than drawing a broken layout.
func (m Model) render() string {
	if m.tooSmallFrame() {
		return m.tooSmall()
	}
	if m.rich {
		return m.renderRich()
	}
	// A mode-3 fault is above every other layer, and so is a confirmation it
	// raised (tun.go).
	if m.tunModal() {
		if m.confirm != confirmNone {
			return m.renderConfirm()
		}
		return m.renderTUN()
	}
	if m.showDetail {
		return m.renderDetail()
	}
	if m.showHelp {
		return m.renderHelp()
	}
	if m.confirm != confirmNone {
		return m.renderConfirm()
	}
	if m.editing {
		return m.renderEdit()
	}
	if m.adding {
		return m.renderAdd()
	}
	if m.renaming {
		return m.renderRename()
	}
	if m.palette {
		return m.renderPalette()
	}
	var b strings.Builder
	lines := m.frameLines()
	for i, ln := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(ln)
	}
	return b.String()
}

// frameLines is the frame as a slice of exactly height lines.
func (m Model) frameLines() []string {
	header := m.header()
	rule := m.rule()

	// The chrome is the header, the two rules and the footer; what is left is
	// the work area. render() has already ruled out a height below minHeight,
	// so the body is always at least a few lines.
	body := m.body(m.height - m.chromeRows())

	out := make([]string, 0, m.height)
	out = append(out, header, rule)
	out = append(out, body...)
	out = append(out, rule)
	out = append(out, m.footer()...)
	return out
}

// tallEnough is the height at which the frame affords two footer lines — the
// system-state line and the actions line as separate zones (§5.9).
const tallEnough = 24

// footerRows is how many lines the state-and-actions footer takes, not counting
// the flash. The rich frame carries its state in the header, so its footer is
// the keybar alone; the flat frame shows both zones when the terminal is tall
// enough and collapses to the actions line below that, the first rung of the
// degradation ladder (§5.9).
func (m Model) footerRows() int {
	if m.rich || m.height < tallEnough {
		return 1
	}
	return 2
}

// flashRows is the line a one-shot message takes. It gets its own row under the
// keybar rather than replacing it: the hints are how the reader acts, and a
// "copied" notice is no reason to take them away.
func (m Model) flashRows() int {
	if m.flash == "" {
		return 0
	}
	return 1
}

// chromeRows is the number of lines the frame spends on everything but the work
// area: the header, the two rules, the footer and any flash (the rich frame
// trades one rule for its tab strip, so it comes to the same five).
func (m Model) chromeRows() int {
	if m.rich {
		return 5 + m.flashRows() // header, tabs, the two rules, the keybar
	}
	return 3 + m.footerRows() + m.flashRows()
}

// keybarRow is the screen row the hints are drawn on — the last line, or the
// one above a flash.
func (m Model) keybarRow() int { return m.height - 1 - m.flashRows() }

// footer is the system-state and actions zones: two lines when the frame can
// afford them, one when it cannot. Collapsed, the two merge — the actions line
// leads with the state (see footerLead) and the hints take what is left. A
// flash follows on its own line.
func (m Model) footer() []string {
	out := make([]string, 0, 3)
	if m.footerRows() == 2 {
		out = append(out, m.statusLine())
	}
	out = append(out, m.actionsLine())
	if m.flash != "" {
		out = append(out, m.flashLine())
	}
	return out
}

// flashLine is the one-shot message under the keybar, tinted by outcome where
// there is colour to tint with.
func (m Model) flashLine() string {
	style := m.th.ok
	if m.flashErr {
		style = m.th.bad
	}
	return style.Render(m.pad(" " + m.flash))
}

// header is the context zone: the product and system status on the left, the
// screen tabs on the right. Tabs are navigation, so when both cannot fit the
// status is truncated to keep the tabs whole.
func (m Model) header() string {
	tabs := m.tabs()
	tw := present.Width(tabs)
	left := " noctis · " + m.headerStatus()
	if tw+1 >= m.width {
		return m.th.title.Render(m.pad(present.TruncateWidth(tabs, m.width)))
	}
	left = present.TruncateWidth(left, m.width-tw-1)
	gap := m.width - present.Width(left) - tw
	return m.th.title.Render(left + strings.Repeat(" ", gap) + tabs)
}

func (m Model) headerStatus() string {
	if s := m.tunStatus(); s != "" {
		return s
	}
	if m.conn != nil {
		ep := ""
		switch {
		case m.connMeta.Mode == 3:
			// Mode 3 has no listener for apps; the machine itself is captured.
			ep = m.cat.T("tui.status.captured")
		case len(m.connMeta.Endpoints) > 0:
			ep = m.connMeta.Endpoints[0]
		}
		return m.cat.T("tui.status.connected", "server", present.Line(m.connMeta.Server), "endpoint", ep, "mode", m.connMeta.Mode)
	}
	if m.connecting {
		return m.cat.T("tui.status.connecting")
	}
	if m.connErr != "" {
		return m.cat.T("tui.status.error", "error", m.connErr)
	}
	return m.cat.T("tui.status.idle", "mode", m.mode)
}

// tabs is "1 Servers 2 Routes …", the current screen bracketed so the mark
// survives with no colour.
func (m Model) tabs() string {
	parts := make([]string, 0, screenCount)
	for s := ScreenServers; s <= screenCount; s++ {
		label := m.cat.T(screenKey(s))
		item := numLabel(int(s)) + " " + label
		if s == m.screen {
			item = "[" + item + "]"
		}
		parts = append(parts, item)
	}
	return strings.Join(parts, " ") + " "
}

func numLabel(n int) string {
	return string(rune('0' + n))
}

// rule is a full-width horizontal line.
func (m Model) rule() string {
	return m.th.rule.Render(strings.Repeat(m.glyphs.HLine(), m.width))
}

// body is the work area for the current screen, padded to exactly n lines.
func (m Model) body(n int) []string {
	// The servers screen is its own master-detail layout (subscriptions left,
	// their servers right); it draws its own panes and cursor.
	if m.screen == ScreenServers {
		return m.styleServersFlatCursor(m.serversMasterFlat(m.width, n))
	}
	// A wide terminal splits a list work area into the list and a detail panel
	// for the focused row — a routing profile or a session (§5.2); a narrow one
	// gives the list the whole width.
	if hasDetail(m.screen) && m.width >= splitAt {
		leftW := m.width - detailWidth - 3 // " | " separator
		left := m.styleCursorRow(fit(m.screenBody(leftW, n), n, leftW))
		right := fit(m.detailForScreen(detailWidth), n, detailWidth)
		return m.compose(left, right, n)
	}

	lines := fit(m.screenBody(m.width, n), n, m.width)
	if hasCursor(m.screen) {
		lines = m.styleCursorRow(lines)
	}
	return lines
}

// screenBody is the current screen's work area at the given width; the height n
// is only needed by the log, which follows its tail.
func (m Model) screenBody(w, n int) []string {
	switch m.screen {
	case ScreenRoutes:
		return m.routesBody()
	case ScreenTraffic:
		return m.trafficBody(w)
	case ScreenLog:
		return m.logBody(n)
	case ScreenTunnels:
		return m.tunnelsBody()
	case ScreenSettings:
		return m.settingsBody(w, n, nil)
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

// splitAt and detailWidth set when and how wide the detail panel is.
const (
	detailWidth = 28
	splitAt     = minWidth + detailWidth + 3
)

// styleServersFlatCursor wraps the focused line of the flat servers layout in
// the selection style: the focused server row when the servers pane is active,
// or the focused subscription row otherwise. With colour off the style is the
// identity and the caret alone marks it. It mirrors styleCursorRow for the
// screen's own two-pane layout.
func (m Model) styleServersFlatCursor(lines []string) []string {
	if len(lines) == 0 {
		return lines
	}
	var row int
	if m.onServersPane() {
		if m.rowCount() == 0 {
			return lines
		}
		row = 1 + (m.cursor - m.top)
	} else {
		subs := m.subscriptions()
		if len(subs) == 0 {
			return lines
		}
		start, _ := windowAround(m.subCursor, len(subs), m.visibleRows())
		row = 1 + (m.subCursor - start)
	}
	if row < 1 || row >= len(lines) {
		return lines
	}
	lines[row] = m.th.selection.Render(lines[row])
	return lines
}

// styleCursorRow wraps the focused list row (the header is index 0, so the
// cursor's row is one below its offset into the window) in the selection style.
// With colour off the style is the identity and the caret alone marks it.
func (m Model) styleCursorRow(lines []string) []string {
	if m.rowCount() == 0 {
		return lines
	}
	row := 1 + (m.cursor - m.top)
	if row < 1 || row >= len(lines) {
		return lines
	}
	lines[row] = m.th.selection.Render(lines[row])
	return lines
}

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
		if m.pane != paneServers {
			return false
		}
		_, ok := m.focusedServer()
		return ok
	case ScreenRoutes:
		return m.cursor >= 0 && m.cursor < len(m.profiles)
	case ScreenTunnels:
		return m.cursor >= 0 && m.cursor < len(m.sessions)
	}
	return false
}

// compose joins a left and right column block line by line with a vertical
// separator, each already fit to its width.
func (m Model) compose(left, right []string, n int) []string {
	sep := " " + m.glyphs.VLine() + " "
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = left[i] + sep + right[i]
	}
	return out
}

// statusLine is the system-state zone: the connection, and on the Routes screen
// the current routing mode, which that screen selects.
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
	if m.screen == ScreenRoutes {
		s += " · " + m.cat.T("tui.routing.current", "mode", m.routingMode())
	}
	return m.th.muted.Render(m.pad(s))
}

// actionsLine is the available-actions zone: the keys that do something here,
// or the filter query while one is being typed or held.
func (m Model) actionsLine() string {
	if m.filtering {
		// Typing a filter takes the whole bar: the query is what the keyboard is
		// doing, and the two keys that end it are the only ones that apply.
		return m.th.muted.Render(m.pad(" / " +
			m.cat.T("tui.filter.prompt", "query", present.Line(m.filter)) +
			"  " + m.cat.T("tui.filter.hint")))
	}
	lead, fields, trailer := m.footerLayout()
	line := " " + lead + strings.Join(fields, "  ")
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
	if m.screen == ScreenSettings {
		// The form counts fields in the focused section, and says so only while
		// the fields have focus — in the sidebar the number would be about a
		// pane the cursor is not in.
		n := len(m.settingsFields())
		if m.setPane != paneFields || n == 0 {
			return ""
		}
		return itoaRich(clamp(m.setField, 0, n-1)+1) + "/" + itoaRich(n)
	}
	if !hasCursor(m.screen) {
		return ""
	}
	n := m.rowCount()
	if n == 0 {
		return ""
	}
	return itoaRich(m.cursor+1) + "/" + itoaRich(n)
}

// footerLayout is the keybar as it is actually drawn: whatever text comes before
// the hints, and the hints that fit. Both the renderer and the mouse read it, so
// a click presses the hint that is on the screen rather than one the width
// dropped (§5.4: every mouse action is a key).
//
// Hints go from the tail, never mid-word: a half-written key is worse than a
// missing one, and the catalog strings are written with each screen's own
// actions first, so what goes is what matters least (§5.9).
func (m Model) footerLayout() (string, []string, string) {
	avail := m.width - 1 // the leading space
	if m.rich {
		avail = m.rw() - 1
	}
	lead := m.footerLead()
	avail -= present.Width(lead)
	trailer := m.footerTrailer()
	if trailer != "" {
		avail -= present.Width(trailer) + 2
	}
	return lead, fitFields(hintFields(m.cat.T(actionsKey(m.screen))), avail), trailer
}

// footerLead is what the collapsed footer carries before its hints. The two
// zones have merged, so the state comes with it: degradation may drop hints, it
// may not drop the mode a connect would use or an error that has not been dealt
// with (§5.8, §5.9). It is the short form — the long status line is what was
// given up for the row — plus the routing on the screen that selects it.
func (m Model) footerLead() string {
	var parts []string
	if m.footerRows() == 1 && !m.rich {
		lead := m.compactStatus()
		if m.screen == ScreenRoutes {
			lead += " · " + m.cat.T("tui.routing.current", "mode", m.routingMode())
		}
		parts = append(parts, lead)
	}
	// A held filter is a chip, not a takeover: it says what is narrowing the
	// list and leaves the hints where they were.
	if m.filter != "" && !m.filtering {
		parts = append(parts, m.cat.T("tui.filter.active", "query", present.Line(m.filter)))
	}
	// The form's draft state belongs beside the key that commits it.
	if m.screen == ScreenSettings && m.settingsDirty() {
		parts = append(parts, "▪ "+m.cat.T("tui.settings.unsaved"))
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

// compactStatus is the connection in its short form: what the rich header shows,
// and what the collapsed footer leads with. The long form (with the endpoint)
// belongs to the status line, which only a tall enough frame draws.
func (m Model) compactStatus() string {
	if s := m.tunStatus(); s != "" {
		return s
	}
	switch {
	case m.conn != nil:
		return m.cat.T("tui.hdr.connected", "server", present.Line(m.connMeta.Server), "mode", m.connMeta.Mode)
	case m.connecting:
		return m.cat.T("tui.status.connecting")
	case m.connErr != "":
		return m.cat.T("tui.status.error", "error", m.connErr)
	}
	return m.cat.T("tui.hdr.idle", "mode", m.mode)
}

// hintFields splits a footer hint string into its "key label" fields; they are
// separated by two spaces in the catalog.
func hintFields(s string) []string {
	out := make([]string, 0, 8)
	for _, f := range strings.Split(s, "  ") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// fitFields keeps the fields that fit in avail columns, joined by two spaces,
// dropping from the tail. The first is always kept, however narrow the line: a
// bar with one hint on it still says more than an empty one.
func fitFields(fields []string, avail int) []string {
	used := 0
	for i, f := range fields {
		w := present.Width(f)
		if i > 0 {
			w += 2
		}
		if i > 0 && used+w > avail {
			return fields[:i]
		}
		used += w
	}
	return fields
}

// actionsKey is the footer hint for a screen: its own actions, or the shared
// one where a screen has none of its own yet.
func actionsKey(s Screen) string {
	switch s {
	case ScreenServers:
		return "tui.actions.servers"
	case ScreenRoutes:
		return "tui.actions.routes"
	case ScreenLog:
		return "tui.actions.log"
	case ScreenTunnels:
		return "tui.actions.tunnels"
	case ScreenSettings:
		return "tui.actions.settings"
	}
	return "tui.actions.base"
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
		s = present.TruncateWidth(s, width)
		if w := present.Width(s); w < width {
			s += strings.Repeat(" ", width-w)
		}
		out[i] = s
	}
	return out
}
