package ui

import (
	"errors"
	"strings"
	"time"

	"noctis/internal/app"
	"noctis/internal/compile"
	"noctis/internal/present"
	"noctis/internal/systemproxy"
)

// The connection card: what the connection is doing, what that means for the
// programs on this machine, and the one thing to do about it. It stands over the
// server list and answers the three questions a reader opens the interface with —
// am I connected, what goes through it, what do I press.
//
// Before it, the state was a phrase in the corner, a local proxy said "connected"
// while no program was using it, and the address a program needs was on another
// screen, cut short.
//
// Its height depends on the frame alone, never on the state: a card that grew
// when a connection failed would push the list down under the reader's cursor.

// cardTall and cardMid are the frame heights at which the card has room for its
// three lines, and for two. Below cardMid there is no card: the state goes to the
// header and the footer, as on the other screens, and the list keeps the rows.
const (
	cardTall = 24
	cardMid  = 18
)

// cardLines is how many lines of the card there are, without the rule under it.
// An empty library has no card: there is nothing to connect, and the first-run
// page is the whole screen.
func (m Model) cardLines() int {
	switch {
	case m.screen != ScreenServers || len(m.subscriptions()) == 0 || m.height < cardMid:
		return 0
	case m.height < cardTall:
		return 2
	}
	return 3
}

// cardRows is the rows the card takes from the work area, the rule included.
func (m Model) cardRows() int {
	if n := m.cardLines(); n > 0 {
		return n + 1
	}
	return 0
}

// card is the connection card's content for the state the model is in.
type card struct {
	tone  tone
	title string
	// took is how long the title's state has lasted, drawn after it; it is the
	// first thing a narrow line gives up.
	took string
	btn  *button
	// body is the lines under the title: what it means, then what to do next.
	// Each is a set of wordings, longest first; the frame's width picks one.
	body [2][]string
	// bodyTone colours the first of them.
	bodyTone tone
}

// full is the title with how long it has been so.
func (c card) full() string {
	if c.took == "" {
		return c.title
	}
	return c.title + " · " + c.took
}

// connCard is the card for the current state.
func (m Model) connCard() card {
	server := present.Line(m.connMeta.Server)
	switch {
	case m.tunModal():
		// The fault's own layer is over this and has the buttons; the card must
		// only not go on saying "connected" behind it.
		return card{tone: toneBad, title: m.tunStatus()}
	case m.crashed && m.connErr != "" && !m.connecting:
		return m.failedCard() // what is left of the session is being cleared away
	case m.connecting && m.cancelling:
		return card{tone: toneBusy, title: m.cat.T("tui.card.cancelling")}
	case m.connecting:
		took := ""
		if d, ok := m.since(m.connectAt); ok && d >= time.Second {
			took = fmtDuration(d)
		}
		return card{tone: toneBusy, title: m.cat.T("tui.card.connecting", "server", m.serverName(m.connectID)), took: took,
			btn: &button{"esc", m.cat.T("tui.btn.cancel"), "esc", btnQuiet},
			body: [2][]string{{m.cat.T("tui.card.connecting.what")},
				m.reachForms(m.mode)}}
	case m.stopping && m.pendingConnect != "":
		return card{tone: toneBusy, title: m.cat.T("tui.card.switching", "server", m.serverName(m.pendingConnect))}
	case m.stopping:
		return card{tone: toneBusy, title: m.cat.T("tui.card.stopping", "server", server)}
	case m.tunRecovering():
		return card{tone: toneBusy, title: m.cat.T("tui.hdr.recovering", "server", server),
			btn:  &button{"x", m.cat.T("tui.btn.disconnect"), "x", btnQuiet},
			body: [2][]string{{m.cat.T("tui.tun.recovering")}, {m.tunDetail}}}
	case m.conn != nil:
		return m.connectedCard(server)
	case m.connErr != "":
		return m.failedCard()
	}
	return m.idleCard()
}

// connectedCard is a live session: how far it reaches, the address a program
// needs where one is needed, and what to do with it.
//
// It is green once the server has answered, or when it cannot be asked; until then
// it is on its way like everything else that is, and one that does not answer has
// a card of its own (check.go).
func (m Model) connectedCard(server string) card {
	shown := m.checkShown()
	if shown == checkBad {
		return m.deafCard(server)
	}
	c := card{tone: toneGood, title: m.cat.T("tui.card.connected", "server", server),
		btn: &button{"x", m.cat.T("tui.btn.disconnect"), "x", btnQuiet}}
	if d, ok := m.since(m.connectedAt); ok {
		c.took = m.fmtAge(d)
	}
	if shown == checkRunning {
		c.tone, c.took = toneBusy, m.cat.T("tui.card.checking")
	}
	switch {
	case m.connMeta.Mode == 0 && len(m.connMeta.Endpoints) > 0:
		addr := m.firstEndpoint()
		long := m.cat.T("tui.card.local.long", "address", addr)
		c.body[0] = []string{long + m.byProfile(), long, m.cat.T("tui.card.local", "address", addr)}
		c.body[1] = []string{m.cat.T("tui.card.local.next.long"), m.cat.T("tui.card.local.next")}
	case m.connMeta.Mode == 3:
		c.body[0] = m.reachForms(3)
		c.body[1] = []string{m.cat.T("tui.card.machine.next")}
		if m.tunWarn != "" {
			// Up, but the broker went on without something: why lookups by name
			// may fail is worth the line more than how it ends.
			c.body[1] = []string{m.tunWarn}
		}
	default:
		c.body[0] = m.reachForms(m.connMeta.Mode)
		c.body[1] = []string{m.cat.T("tui.card.system.next")}
	}
	if shown == checkOK && m.tunWarn == "" {
		// What sites see is worth the line more than how to change it: the keys
		// are on the bar below.
		c.body[1] = m.exitForms()
	}
	m.warnDirect(&c)
	return c
}

// idleCard is no session: what a connection would cover, and how to choose.
func (m Model) idleCard() card {
	c := card{tone: toneDim, title: m.cat.T("tui.card.idle"),
		btn: &button{"↵", m.cat.T("tui.btn.connect"), m.keyName("↵"), btnGreen},
		body: [2][]string{m.reachForms(m.mode),
			{m.cat.T("tui.card.idle.next.long"), m.cat.T("tui.card.idle.next"), m.cat.T("tui.card.idle.next.short")}}}
	if m.held != heldNone {
		c.tone, c.title = toneWarn, m.cat.T("tui.held")
		c.body = [2][]string{{m.cat.T("tui.held.grace.long"), m.cat.T("tui.held.grace")},
			{m.cat.T("tui.held.grace.next.long"), m.cat.T("tui.held.grace.next")}}
		if m.held == heldStuck {
			c.body = [2][]string{{m.cat.T("tui.held.stuck.long"), m.cat.T("tui.held.stuck")},
				{m.cat.T("tui.held.stuck.next.long"), m.cat.T("tui.held.stuck.next")}}
		}
		if _, ok := m.focusedServer(); !ok {
			c.btn = nil
		}
		return c
	}
	s, ok := m.focusedServer()
	switch {
	case !ok && len(m.subServers()) > 0:
		// The subscriptions pane has the cursor: Enter goes to its servers.
		c.btn = &button{"↵", m.cat.T("tui.btn.openGroup"), m.keyName("↵"), btnQuiet}
	case !ok:
		c.btn = nil
	case len(s.Unsupported) > 0:
		c.btn, c.bodyTone = nil, toneWarn
		c.body[0] = []string{m.unsupportedText(s)}
	}
	if c.bodyTone != toneWarn {
		m.warnDirect(&c)
	}
	return c
}

// failedCard is a connection that did not come up, or one whose core stopped. It
// stays until the reader connects or dismisses it: a failure that scrolled away
// with the next key press is one they may never have seen.
func (m Model) failedCard() card {
	c := card{tone: toneBad, title: m.cat.T("tui.card.failed", "server", m.failName),
		btn:      &button{"↵", m.cat.T("tui.btn.connect"), m.keyName("↵"), btnGreen},
		body:     [2][]string{{m.connErr}, {m.cat.T(m.failNext())}},
		bodyTone: toneText}
	if m.crashed {
		c.title = m.cat.T("tui.card.crashed", "server", m.failName)
	}
	if s, ok := m.focusedServer(); ok && s.ID == m.failID {
		c.btn.label = m.cat.T("tui.btn.retry")
	} else if !ok {
		c.btn = nil
	}
	return c
}

// warnDirect replaces what a reach covers with the fact that nothing goes through
// the server, when the routing says so. "Every program" would be true of the
// reach and false of the connection.
func (m Model) warnDirect(c *card) {
	if m.effectiveRouting() != "direct" {
		return
	}
	c.bodyTone = toneWarn
	c.body[0] = []string{m.cat.T("tui.card.direct.long"), m.cat.T("tui.card.direct")}
}

// reachLine is a reach and what it covers, and the profile that decides within it
// when one does.
func (m Model) reachLine(mode int) string {
	return m.reachName(mode) + ": " + m.reachCovers(mode) + m.byProfile()
}

// reachForms is reachLine in as many lengths as it has. A profile that decides
// is worth more than the reminder of what the reach covers, so a narrow line
// keeps the two names and drops the clause between them.
func (m Model) reachForms(mode int) []string {
	return []string{m.reachLine(mode), m.reachName(mode) + m.byProfile()}
}

// byProfile is the clause that says a routing profile picks what goes through the
// server, or "" when everything does.
func (m Model) byProfile() string {
	if name, ok := m.activeProfile(); ok && m.effectiveRouting() == "rules" {
		return m.cat.T("tui.card.byProfile", "name", name)
	}
	return ""
}

// unsupportedText says why no core runs a server.
func (m Model) unsupportedText(s app.ServerSummary) string {
	return m.cat.T("tui.card.unsupported", "server", present.Line(s.Name), "reason", present.Line(strings.Join(s.Unsupported, "; ")))
}

// serverName is a server's name by id, for a state that only knows the id.
func (m Model) serverName(id string) string {
	for i := range m.servers {
		if m.servers[i].ID == id {
			return present.Line(m.servers[i].Name)
		}
	}
	return ""
}

// fail records why a connection is not there, for the card, the header and the
// log screen. err picks the next step; a nil err is a core that stopped by
// itself.
func (m *Model) fail(id, name, text string, err error) {
	m.connErr, m.failID, m.failName, m.crashed, m.failStep = text, id, name, err == nil, failStep(err)
}

// failReason is an error as the card says it: without the pointer meant for a
// command line, whose place the step below it takes.
func failReason(err error) string {
	return present.Line(strings.TrimSuffix(err.Error(), " (see `noctis doctor`)"))
}

// clearFailure forgets the last failure.
func (m *Model) clearFailure() {
	m.connErr, m.failID, m.failName, m.crashed, m.failStep = "", "", "", false, ""
}

// failNext is the catalog key of what to do about the last failure.
func (m Model) failNext() string {
	if m.failStep == "" {
		return failStep(nil)
	}
	return m.failStep
}

// failStep picks what to try next from what went wrong. The reason itself is
// always on the line above; this is the half a bare error leaves out. A core that
// would not start, or stopped, has said why in its own output, which is where
// everything unnamed here points too.
func failStep(err error) string {
	switch {
	case errors.Is(err, app.ErrNoInstalledCore):
		return "tui.fail.core"
	case errors.Is(err, app.ErrNoCore), errors.Is(err, compile.ErrUnsupported):
		return "tui.fail.server"
	case errors.Is(err, app.ErrTUNUnavailable), errors.Is(err, systemproxy.ErrUnsupported):
		return "tui.fail.reach"
	}
	return "tui.fail.log"
}

// cardMark is the mark before the title: the spinner while something is on its
// way, a still square otherwise. Its colour is the state's; the title says the
// state in words.
func (m Model) cardMark(busy bool) string {
	still := "*"
	if m.rich {
		still = "▪"
	}
	if !busy {
		return still
	}
	return m.spinner(still)
}

// cardView is the card's lines at width w, without the rule under it.
func (m Model) cardView(w int) []string {
	n := m.cardLines()
	if n == 0 {
		return nil
	}
	c := m.connCard()
	mark := m.cardMark(c.tone == toneBusy)
	btnW := 0
	if c.btn != nil {
		btnW = m.buttonWidth(*c.btn)
	}
	title := fitText(w-4-btnW-2, c.full(), c.title)
	left := " " + m.paint(c.tone, mark) + " " + m.paint(toneStrong, title)
	gap := w - (3 + present.Width(title)) - btnW - 1
	if gap < 0 {
		gap = 0
	}
	line := left + strings.Repeat(" ", gap)
	if c.btn != nil {
		line += m.drawButton(*c.btn)
	}
	out := []string{line}
	bodyW := w - 4
	first := fitText(bodyW, c.body[0]...)
	second := fitText(bodyW, c.body[1]...)
	tone := c.bodyTone
	if n == 2 {
		// One line for both. A failure gives up the second half of its next step
		// before the end of the reason; any other state keeps what it means.
		if c.tone == toneBad && second != "" {
			step, _, _ := strings.Cut(second, " · ")
			first = fitText(bodyW, first+" · "+second,
				truncEllipsis(c.body[0][0], maxInt(bodyW-present.Width(step)-3, bodyW/2))+" · "+step, first)
		}
		return append(out, "   "+m.paint(tone, first))
	}
	return append(out, "   "+m.paint(tone, first), "   "+m.paint(toneDim, second))
}

// cardButtonAt maps a click to the card's button. The geometry is cardView's:
// the button ends one column short of the width, on the card's first line.
func (m Model) cardButtonAt(x, y int) (button, bool) {
	if m.cardLines() == 0 || y != m.bodyTop() {
		return button{}, false
	}
	c := m.connCard()
	if c.btn == nil {
		return button{}, false
	}
	w, left := m.bodyWidth(), 0
	if m.rich {
		left = 1 // the panel's margin
	}
	end := left + w - 1
	if start := end - m.buttonWidth(*c.btn); x >= start && x < end {
		return *c.btn, true
	}
	return button{}, false
}

// bodyWidth is the width of the work area.
func (m Model) bodyWidth() int {
	if m.rich {
		return m.rw() - 2
	}
	return m.width
}

// bodyTop is the first row of the work area: below the header and the rule, and
// on the rich path the tab strip between them.
func (m Model) bodyTop() int {
	if m.rich {
		return 3
	}
	return 2
}
