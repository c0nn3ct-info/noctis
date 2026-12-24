package ui

import (
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/present"
	"noctis/internal/privileged"
)

// Mode 3 when its capture faults (§5, "capture crash while active", "restore
// fails"). The broker keeps the machine fail-closed and never retries by
// itself, so nothing leaves the Mac until its owner says what next — and the
// owner is whoever runs this interface. The surface is therefore a modal that
// does not go away by itself: the machine has no network, and every other key
// would be a distraction from the one decision that gives it back.
//
// Retry is the expected choice (green, Enter): it keeps the filter up and asks
// for the capture again. Restore is the consequential one (red, R): it takes
// the capture down, so traffic leaves outside the tunnel from then on, and it
// asks first. A broker that restarted and is inside its grace window is a wait,
// not a fault, and gets one calm line in the header instead.

// tunWatchWait is how long one watch waits on the broker before the answer
// comes back unchanged. Each reply re-arms it, so this is also the most a
// broker gone silent takes to be noticed; the broker cuts anything longer than
// privileged.MaxWatch.
const tunWatchWait = 25 * time.Second

// tunWatchBackoff is the pause after a watch that failed — the broker down, or
// restarting — before the next is asked, so the interface does not spin on a
// socket that is not there. A var so a test can shorten it.
var tunWatchBackoff = 5 * time.Second

// tunWatchMsg is a watch's answer, for the session it was armed for. note is
// why the session's last attempt to get back to a restarted broker failed,
// already sanitised; "" when it did not, or none was made.
type tunWatchMsg struct {
	id   string
	info privileged.TUNInfo
	err  error
	note string
}

// tunRearmMsg asks for the next watch once a failed one has waited out its
// back-off.
type tunRearmMsg struct{ id string }

// heldKind is a network Noctis keeps closed with no session of this interface's
// behind it: after a power loss or a crash the service blocks everything from
// boot, and whoever opens the interface then has no network and must read why.
type heldKind int

const (
	heldNone  heldKind = iota
	heldGrace          // for a session to come back, at most a minute
	heldStuck          // blocked, or a teardown that has not finished: no end in sight
)

// heldAsks bounds the questions put to a service that does not answer: about a
// minute of ticks, which a service starting with the machine is well within.
const heldAsks = int(time.Minute / reloadInterval)

// asksHeld says whether the next tick asks about the network again: while it is
// held, and while the service has yet to answer. The interface can be up before
// the service right after a boot, and what the service does first is hold it.
func (m Model) asksHeld() bool {
	return m.held != heldNone || m.heldUnanswered > 0 && m.heldUnanswered < heldAsks
}

// heldMsg is the capture's state, asked for as the interface opens and then on a
// tick for as long as asksHeld.
type heldMsg struct {
	info privileged.TUNInfo
	err  error
}

func (m Model) heldCmd() tea.Cmd {
	svc := m.svc
	return func() tea.Msg {
		info, err := svc.TUNState()
		return heldMsg{info: info, err: err}
	}
}

// applyHeld takes heldMsg. Without a service there is nothing to hold the
// network, and a session of this interface's has a watch of its own.
func (m *Model) applyHeld(msg heldMsg) {
	was := m.held
	m.held = heldNone
	if msg.err != nil {
		m.heldUnanswered++
	} else {
		m.heldUnanswered = 0
	}
	switch {
	case msg.err != nil || m.conn != nil:
		return
	case msg.info.Pending || msg.info.Phase == privileged.PhaseBlocked:
		m.held = heldStuck
	case msg.info.Phase == privileged.PhaseRecovering:
		m.held = heldGrace
	case was != heldNone && msg.info.Phase == privileged.PhaseOff && !m.connecting:
		m.say(m.cat.T("tui.held.over"))
	}
}

// tunDoneMsg is the outcome of a Retry or a Restore, and the state read right
// after it, so the frame need not wait on the watch to show where it landed.
type tunDoneMsg struct {
	restore bool
	quit    bool // a restore asked for on the way out: leave once it is done
	err     error
	info    privileged.TUNInfo
	infoOK  bool
}

// tunWatchCmd long-polls the capture's phase for one session. The watch runs on
// a connection of its own (the app's), never the lease's.
func (m Model) tunWatchCmd(id string, since uint64) tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		info, err := svc.WatchTUN(since, tunWatchWait)
		note := ""
		if w, ok := svc.TUNWatched(); ok && w.Err != nil {
			note = present.Line(w.Err.Error())
		}
		return tunWatchMsg{id: id, info: info, err: err, note: note}
	}
}

// tunRetryCmd raises the capture again, then reads where it landed.
func (m Model) tunRetryCmd() tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		err := svc.RetryTUN()
		info, serr := svc.TUNState()
		return tunDoneMsg{err: err, info: info, infoOK: serr == nil}
	}
}

// tunRestoreCmd takes the capture down and ends the session. On success there
// is no state left to read: the session is gone, and its stream closing is
// what clears the rest. quit carries a restore asked for on the way out.
func (m Model) tunRestoreCmd(quit bool) tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		if err := svc.RestoreTUN(); err != nil {
			info, serr := svc.TUNState()
			return tunDoneMsg{restore: true, quit: quit, err: err, info: info, infoOK: serr == nil}
		}
		return tunDoneMsg{restore: true, quit: quit}
	}
}

// tunWatching reports whether an answer for id is still wanted: the session
// the watch was armed for is the one this interface owns.
func (m Model) tunWatching(id string) bool {
	return m.conn != nil && id != "" && id == m.tunWatchID
}

// tunBlocked reports whether the owned mode-3 session is fail-closed waiting on
// its owner: the broker says blocked, or a restore failed and kept the filter.
func (m Model) tunBlocked() bool {
	return m.conn != nil && m.connMeta.Mode == 3 &&
		(m.tunPhase == privileged.PhaseBlocked || m.tunRestoreFailed)
}

// tunRecovering is the broker's grace window after it restarted.
func (m Model) tunRecovering() bool {
	return m.conn != nil && m.connMeta.Mode == 3 && m.tunPhase == privileged.PhaseRecovering
}

// tunEnded reports a capture gone under a live mode-3 session that this
// interface did not restore: the broker's grace ran out, or it restored for an
// owner it thought had left. The session's core still runs, but traffic no
// longer reaches it — it leaves outside the tunnel — so the session must not go
// on looking captured.
//
// A restore of this interface's that has gone out and not answered yet is not
// an end either: the watch may hear the capture go before the restore's own
// answer arrives.
func (m Model) tunEnded() bool {
	return m.conn != nil && m.connMeta.Mode == 3 && m.tunPhase == privileged.PhaseOff && !m.tunRestored && !m.tunRestoring
}

// tunModal reports whether a mode-3 fault holds the screen: blocked, or ended.
func (m Model) tunModal() bool { return m.tunBlocked() || m.tunEnded() }

// applyTUN takes a state the broker reported. A capture that is up again (or
// gone) ends whatever a failed restore or retry left on the screen. A fault
// arriving closes a confirmation that was open for something else: the
// question was asked of a machine that has since changed under it.
func (m *Model) applyTUN(info privileged.TUNInfo) {
	m.tunPhase, m.tunGen = info.Phase, info.Gen
	m.tunWarn = ""
	if info.Phase == privileged.PhaseActive {
		m.tunWarn = present.Line(info.Warning)
	}
	if info.Phase != privileged.PhaseBlocked {
		m.tunRestoreFailed, m.tunDetail = false, ""
	}
	switch {
	case m.tunBlocked():
		if m.confirm != confirmRestoreTUN && m.confirm != confirmQuitRestore {
			m.confirm = confirmNone
		}
	case m.tunEnded():
		if m.confirm != confirmQuit {
			m.confirm = confirmNone
		}
	}
}

// RestoredOnQuit reports whether the program left through a restore of a
// blocked capture, so the launcher can say, on the terminal the interface gave
// back, that the network is the machine's own again.
func (m Model) RestoredOnQuit() bool { return m.tunRestoredOnQuit }

// ForcedRestoreOnQuit reports whether the program left by a forced quit while
// blocked: the session's end took the capture down, and the launcher, which
// can ask the app how that went, says whether the network came back.
func (m Model) ForcedRestoreOnQuit() bool { return m.tunForcedQuit }

// tunUpdate handles the mode-3 messages; ok is false for any other.
func (m Model) tunUpdate(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case heldMsg:
		m.applyHeld(msg)
		return m, nil, true
	case tunWatchMsg:
		if !m.tunWatching(msg.id) {
			return m, nil, true // a session that has ended: let its watch lapse
		}
		if msg.err != nil {
			id := msg.id
			return m, tea.Tick(tunWatchBackoff, func(time.Time) tea.Msg { return tunRearmMsg{id: id} }), true
		}
		m.applyTUN(msg.info)
		// The reconnect's reason is what the block or the status line says,
		// unless the interface has a reason of its own there (a retry's
		// refusal); a reason that went away goes from the screen too.
		if m.tunDetail == "" || m.tunDetail == m.tunNote {
			m.tunDetail = msg.note
		}
		m.tunNote = msg.note
		return m, m.tunWatchCmd(msg.id, m.tunGen), true
	case tunRearmMsg:
		if !m.tunWatching(msg.id) {
			return m, nil, true
		}
		return m, m.tunWatchCmd(msg.id, m.tunGen), true
	case tunDoneMsg:
		m.tunBusy = false
		if msg.restore {
			m.tunRestoring = false
		}
		if msg.infoOK {
			m.applyTUN(msg.info)
		}
		switch {
		case msg.err != nil:
			detail := msg.err.Error()
			if errors.Is(msg.err, privileged.ErrRestoreFailed) {
				m.tunRestoreFailed = true
				// The sentinel's own words repeat what the line above says; the
				// broker's reason is what follows them.
				detail = strings.TrimPrefix(detail, privileged.ErrRestoreFailed.Error()+": ")
			}
			m.tunDetail = present.Line(detail)
		case msg.restore:
			m.tunPhase, m.tunRestoreFailed, m.tunDetail, m.tunRestored = privileged.PhaseOff, false, "", true
			m.say(m.cat.T("tui.tun.restored"))
			if msg.quit {
				m.tunRestoredOnQuit = true
				next, cmd := m.doQuit()
				return next.(Model), cmd, true
			}
		}
		return m, nil, true
	}
	return m, nil, false
}

// tunKey is the keyboard while a fault holds the screen. While blocked only its
// two choices act, and q asks the restore question first: leaving ends the
// session, which is a restore, and a restore is not made without its warning.
// Everything else — Esc, x, the screen keys — is held, since each would either
// hide a machine with no network or end the session unasked. ctrl+c is
// handled before this, with the same question.
func (m Model) tunKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.tunBusy {
		return m, nil
	}
	if m.tunEnded() {
		return m.tunEndedKey(k)
	}
	switch k.String() {
	case "enter", "r":
		m.tunBusy, m.tunDetail = true, ""
		return m, m.tunRetryCmd()
	case "R":
		m.confirm, m.confirmID, m.confirmName = confirmRestoreTUN, "", ""
	case "q":
		m.confirm, m.confirmID, m.confirmName = confirmQuitRestore, "", ""
	}
	return m, nil
}

// tunEndedKey is the keyboard once the capture has ended under the session.
// Traffic already leaves outside the tunnel, so there is no warning to give:
// Disconnect ends the session, and Retry ends it and connects the server
// again, which raises a new capture — its gateway is a new one, which the
// session's core can only dial after it is built again. q leaves the usual way.
func (m Model) tunEndedKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "enter", "r":
		m.tunBusy, m.pendingConnect = true, m.connMeta.ServerID
		return m.disconnect()
	case "x":
		m.tunBusy = true
		return m.disconnect()
	case "q":
		return m.quit()
	}
	return m, nil
}

// tunButtons is the fault's footer, secondary first and primary last, the order
// every overlay here uses. Blocked: Restore red, Retry green. Ended: Disconnect
// red, Retry green.
func (m Model) tunButtons() []button {
	if m.tunEnded() {
		return []button{
			{"x", m.cat.T("tui.tun.disconnect"), "x", btnRed},
			{"↵", m.cat.T("tui.tun.retry"), "↵", btnGreen},
		}
	}
	return []button{
		{"R", m.cat.T("tui.tun.restore"), "R", btnRed},
		{"↵", m.cat.T("tui.tun.retry"), "↵", btnGreen},
	}
}

// tunSentence is what the fault's layer says first.
func (m Model) tunSentence() string {
	if m.tunEnded() {
		return m.cat.T("tui.tun.ended")
	}
	return m.cat.T("tui.tun.blocked")
}

// tunSmall is the fault in the one line the too-small screen has room for, with
// the keys that act there.
func (m Model) tunSmall() string {
	if m.tunEnded() {
		return m.keyName(m.cat.T("tui.tun.endedSmall"))
	}
	return m.keyName(m.cat.T("tui.tun.small"))
}

// tunHints are the keys the fault's layer takes, for the keybar under it.
func (m Model) tunHints() []hint {
	buttons := m.buttons()
	out := make([]hint, 0, len(buttons))
	for _, b := range buttons {
		out = append(out, hint{b.key, strings.ToLower(b.label)})
	}
	return out
}

// tunNotes is what the block says under its sentence: a restore that failed,
// the broker's reason for the last refusal, and whether a choice is running.
// Each is one or more wrapped lines; the reason is already sanitised.
func (m Model) tunNotes(w int) (failed, detail, working []string) {
	if m.tunRestoreFailed {
		failed = wrapWidth(m.cat.T("tui.tun.restoreFailed"), w)
	}
	if m.tunDetail != "" {
		detail = wrapWidth(m.tunDetail, w)
	}
	if m.tunBusy {
		working = []string{m.cat.T("tui.tun.working")}
	}
	return failed, detail, working
}

// renderTUN is the flat fault layer: the sentence, the notes, the buttons on the last
// line where a click finds them.
func (m Model) renderTUN() string {
	var lines []string
	for _, ln := range wrapWidth(m.tunSentence(), m.width-1) {
		lines = append(lines, " "+ln)
	}
	failed, detail, working := m.tunNotes(m.width - 1)
	for _, group := range [][]string{failed, detail, working} {
		if len(group) == 0 {
			continue
		}
		lines = append(lines, "")
		for _, ln := range group {
			lines = append(lines, " "+ln)
		}
	}
	body := fit(lines, m.height-1, m.width)
	body = append(body, m.pad(" "+m.buttonRowFlat(m.buttons())))
	return strings.Join(body, "\n")
}

// tunContentRich is the block inside the rich modal, whose red border says what
// kind of layer it is.
func (m Model) tunContentRich() []string {
	rs := m.rs
	w := m.modalWidth()
	var lines []string
	for _, ln := range wrapWidth(m.tunSentence(), w) {
		lines = append(lines, rs.title.Render(ln))
	}
	failed, detail, working := m.tunNotes(w)
	for _, g := range []struct {
		lines []string
		style func(...string) string
	}{{failed, rs.red.Render}, {detail, rs.dim.Render}, {working, rs.yellow.Render}} {
		if len(g.lines) == 0 {
			continue
		}
		lines = append(lines, "")
		for _, ln := range g.lines {
			lines = append(lines, g.style(ln))
		}
	}
	return append(lines, "", m.buttonRowRich(m.buttons()))
}
