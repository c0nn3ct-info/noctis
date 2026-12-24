package ui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/present"
)

// Whether the connection carries anything. A core that has started says nothing
// about the server behind it: with a wrong key or a closed port it starts all the
// same, and "connected" over it is the one lie a reader of this screen acts on.
// So a session is asked for one page through its server as soon as it is up, and
// the card goes green when the answer arrives, not before.
//
// The request is part of looking after the session, like its log and its
// capture's watch, and not of drawing the screen: it goes on while the window is
// not focused, which is when the reader is in the browser and the connection
// matters.

// How often the question is put. A server that answered is asked again as often
// as the extension asks; one that did not is asked sooner, since its coming back
// is what the reader is waiting for. checkSure is the pause before a server that
// has been answering is asked a second time: a laptop waking up, or one lost
// packet, is not a server that has stopped working. Vars, so a test need not wait.
var (
	checkEvery = 5 * time.Minute
	checkAgain = 30 * time.Second
	checkSure  = 4 * time.Second
)

// checkStale is the age at which an answer is worth asking for again when the
// reader comes back to the window.
const checkStale = time.Minute

// checkState is what is known of the server behind the session.
type checkState int

const (
	checkNone    checkState = iota // not asked, or it cannot be told
	checkRunning                   // asked for the first time and not answered yet
	checkOK
	checkBad
)

// liveCheck is the session's check: what the last one came to and what is on its
// way.
type liveCheck struct {
	state checkState
	res   app.CheckResult
	at    time.Time // when the answer in res arrived
	// gen numbers the questions. An answer or a timer that carries another
	// number belongs to a question nobody is waiting for any more.
	gen   int
	out   bool // a question is out
	asked bool // the reader asked it, and is told what it came to
	doubt bool // a server that has been answering did not, once
	// log is what the core wrote while the question was out. When a request
	// fails the reason is as a rule only there.
	log []string
}

// maxCheckLog bounds the lines kept with a check; a busy core writes many.
const maxCheckLog = 64

// checkedMsg is an answer, and checkTickMsg the time for the next question.
type (
	checkedMsg struct {
		gen int
		res app.CheckResult
	}
	checkTickMsg struct{ gen int }
)

// checksOn reports whether the interface asks by itself. The key asks anyway.
func (m Model) checksOn() bool { return m.pref("testConnection") != "false" }

// startCheck puts the question. asked marks the reader's own, whose outcome is
// said in words wherever they are.
func (m Model) startCheck(asked bool) (Model, tea.Cmd) {
	switch {
	case m.conn == nil || m.stopping:
		return m, nil
	case m.connMeta.Mode == 3 && (m.tunModal() || m.tunRecovering()):
		// Nothing leaves the machine; that has a screen of its own. The question
		// waits until it is over, and so does one that was out as it began.
		m.live.gen++
		m.live.out, m.live.asked = false, false
		return m, checkTick(checkAgain, m.live.gen)
	case m.live.out:
		m.live.asked = m.live.asked || asked
		return m, nil
	}
	m.live.gen++
	m.live.out, m.live.asked, m.live.log = true, asked, nil
	c, gen := m.conn, m.live.gen
	return m, func() tea.Msg { return checkedMsg{gen: gen, res: c.Check(context.Background())} }
}

func checkTick(after time.Duration, gen int) tea.Cmd {
	return tea.Tick(after, func(time.Time) tea.Msg { return checkTickMsg{gen: gen} })
}

// checkUpdate is the check's part of the update loop.
func (m Model) checkUpdate(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case checkTickMsg:
		if msg.gen != m.live.gen || !m.checksOn() {
			return m, nil, true // superseded, or switched off since
		}
		next, cmd := m.startCheck(false)
		return next, cmd, true
	case checkedMsg:
		if msg.gen != m.live.gen || !m.live.out || m.stopping {
			// A session on its way down answers nothing: the question fails with
			// the core it was put through, and says nothing about the server.
			return m, nil, true
		}
		next, cmd := m.checked(msg.res)
		return next, cmd, true
	}
	return m, nil, false
}

// checked takes an answer in and arranges the next question.
func (m Model) checked(res app.CheckResult) (Model, tea.Cmd) {
	was, asked := m.live.state, m.live.asked
	m.live.out, m.live.asked = false, false
	if !res.Known {
		m.live.state, m.live.res, m.live.doubt = checkNone, res, false
		if asked {
			m.warn(m.cat.T("tui.check.unknown"))
		}
		return m, nil
	}
	if !res.OK && was == checkOK && !m.live.doubt && !asked {
		m.live.doubt = true
		return m, checkTick(checkSure, m.live.gen)
	}
	m.live.res, m.live.at, m.live.doubt = res, clock(), false
	m.tick(m.live.at)
	next := checkEvery
	m.live.state = checkOK
	if !res.OK {
		m.live.state, next = checkBad, checkAgain
	}
	if asked {
		if res.OK {
			m.say(m.exitForms()[0] + ".")
		} else {
			m.warn(m.deafWhy()[0])
		}
	}
	if !m.checksOn() {
		return m, nil
	}
	return m, checkTick(next, m.live.gen)
}

// recheck asks again when the reader comes back to the window and what is on the
// card is old, or bad news.
func (m Model) recheck() (Model, tea.Cmd) {
	if m.conn == nil || m.live.out || !m.checksOn() || m.live.state != checkOK && m.live.state != checkBad {
		return m, nil
	}
	if m.live.state == checkOK && clock().Sub(m.live.at) < checkStale {
		return m, nil
	}
	return m.startCheck(false)
}

// noteCheckLine keeps a line the core wrote while a question was out, and for a
// moment after the answer: the two come by different ways and either can be first.
func (m *Model) noteCheckLine(line string) {
	late := m.live.state == checkBad && clock().Sub(m.live.at) < 2*time.Second
	if (m.live.out || late) && len(m.live.log) < maxCheckLog {
		m.live.log = append(m.live.log[:len(m.live.log):len(m.live.log)], line)
	}
}

// checkConnection is the key: ask now.
func (m Model) checkConnection() (tea.Model, tea.Cmd) {
	if m.refuse("session.check") {
		return m, nil
	}
	return m.startCheck(true)
}

// checkShown is the state the screen shows. A question the interface repeats by
// itself changes nothing until it is answered; the first one, and one the reader
// asked, are shown on their way.
func (m Model) checkShown() checkState {
	if m.live.out && (m.live.state == checkNone || m.live.asked) {
		return checkRunning
	}
	return m.live.state
}

// deaf reports a session that is up and carries nothing.
func (m Model) deaf() bool { return m.conn != nil && !m.stopping && m.checkShown() == checkBad }

// exitPlace is the address and the country sites see, or "".
func (m Model) exitPlace() string {
	addr := present.Line(m.live.res.Address)
	if addr == "" {
		return ""
	}
	if country := present.CountryName(m.live.res.Country); country != "" {
		return m.cat.T("tui.check.place", "address", addr, "country", country)
	}
	return addr
}

// exitForms is what an answer says, longest first.
func (m Model) exitForms() []string {
	latency := fmtLatency(m.live.res.LatencyMs)
	answers := m.cat.T("tui.check.answers", "latency", latency)
	place := m.exitPlace()
	if place == "" {
		return []string{answers}
	}
	return []string{
		m.cat.T("tui.check.exit.long", "place", place, "latency", latency),
		m.cat.T("tui.check.exit", "place", place),
		m.cat.T("tui.check.exit", "place", present.Line(m.live.res.Address)),
	}
}

// deafCard is a session whose server does not answer. The core is up and the
// machine's programs are being sent to it, so this is worse than no connection
// and must not look like one that works.
func (m Model) deafCard(server string) card {
	return card{tone: toneBad, title: m.cat.T("tui.card.deaf", "server", server),
		btn:      &button{"t", m.cat.T("tui.btn.checkAgain"), "t", btnGreen},
		body:     [2][]string{m.deafWhy(), m.deafNext()},
		bodyTone: toneText}
}

// deafWhy says why nothing gets through, as far as it can be told, longest first.
func (m Model) deafWhy() []string {
	why := app.WhyChecked(m.live.res.Err, m.live.log)
	errText := present.Line(m.live.res.Err)
	return []string{
		m.cat.T("tui.deaf."+string(why)+".long", "error", errText),
		m.cat.T("tui.deaf."+string(why), "error", errText),
	}
}

// deafNext is what to do about it. Where the programs of the machine have been
// pointed at this server, that they have no network until something is done comes
// first.
func (m Model) deafNext() []string {
	switch m.connMeta.Mode {
	case 0:
		if m.deafStale() {
			return []string{m.cat.T("tui.deaf.next.sub.long"), m.cat.T("tui.deaf.next.sub"), m.cat.T("tui.deaf.next")}
		}
		return []string{m.cat.T("tui.deaf.next")}
	case 3:
		return []string{m.cat.T("tui.deaf.next.machine.long"), m.cat.T("tui.deaf.next.machine")}
	}
	return []string{m.cat.T("tui.deaf.next.system.long"), m.cat.T("tui.deaf.next.system")}
}

// deafStale reports a failure of the kind a provider's change of settings makes,
// on a server that came with a subscription: fetching it again may be all it
// takes.
func (m Model) deafStale() bool {
	switch app.WhyChecked(m.live.res.Err, m.live.log) {
	case app.CheckName, app.CheckRefused, app.CheckCertificate, app.CheckReality, app.CheckAuth, app.CheckClosed:
	default:
		return false
	}
	for i := range m.servers {
		if m.servers[i].ID == m.connMeta.ServerID {
			return groupKeyOf(m.servers[i]) == m.selectedSubKey() && strings.HasPrefix(m.selectedSubKey(), "sub:")
		}
	}
	return false
}

// checkLine is the check on the Traffic screen: what it came to and when.
func (m Model) checkLine() string {
	switch m.checkShown() {
	case checkRunning:
		return m.cat.T("tui.card.checking")
	case checkBad:
		return m.deafWhy()[1]
	case checkOK:
		text := m.cat.T("tui.check.answers.short", "latency", fmtLatency(m.live.res.LatencyMs))
		if d, ok := m.since(m.live.at); ok {
			text += " · " + m.cat.T("tui.check.asked", "age", m.fmtAgo(d))
		}
		return text
	}
	return ""
}

// offNoCheck is why the server cannot be asked now, or "".
func offNoCheck(m Model) string {
	switch {
	case m.conn == nil || m.stopping:
		return m.cat.T("tui.off.session")
	case m.tunRecovering():
		return m.cat.T("tui.off.check.recovering")
	case m.effectiveRouting() == "direct":
		return m.cat.T("tui.off.check.direct")
	}
	return ""
}
