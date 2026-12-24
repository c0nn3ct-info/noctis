package ui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/present"
)

// How far a connection reaches: one app, the programs that follow the system
// proxy, or the whole machine. The command line numbers these — modes 0, 2 and 3,
// after the plan — and the numbers are fine there, where they are typed beside
// their documentation. On a screen "mode 2" says nothing to a reader who has not
// read it, so here a reach has a name and says what it covers.
//
// `m` opens the choice rather than stepping to the next one. Two of the three
// rewrite machine-wide state, and stepping through them meant answering a
// question about the system proxy on the way to somewhere else. The list says
// what each one changes on the line under its name, which is the confirmation
// §5.8 asks for; it opens on the reach in use, so Enter by reflex changes
// nothing.
//
// The first connection there has ever been opens the choice too. Out of the box
// only the apps given an address go through the server, and a reader who does not
// know that connects, finds the browser as it was, and takes the program for a
// broken one. Enter twice still connects as the default would.
//
// A choice holds until the interface is closed; Tab makes it the one to start
// with. That is never done unasked: "noctis up" starts with the same setting, in
// scripts too.

// reaches are the reaches in the order they widen.
var reaches = []int{0, 2, 3}

// reachName is a reach by name.
func (m Model) reachName(mode int) string {
	switch mode {
	case 2:
		return m.cat.T("tui.reach.system")
	case 3:
		return m.cat.T("tui.reach.machine")
	}
	return m.cat.T("tui.reach.local")
}

// reachCovers is what goes through the server under a reach, in a clause: the
// card says it after the name.
func (m Model) reachCovers(mode int) string {
	switch mode {
	case 2:
		return m.cat.T("tui.reach.system.covers")
	case 3:
		return m.cat.T("tui.reach.machine.covers")
	}
	return m.cat.T("tui.reach.local.covers")
}

// reachChanges is what choosing a reach does to the machine, and what undoes it.
func (m Model) reachChanges(mode int) string {
	switch mode {
	case 2:
		return m.cat.T("tui.reach.system.changes")
	case 3:
		return m.cat.T("tui.reach.machine.changes")
	}
	return m.cat.T("tui.reach.local.changes")
}

// reachAside is what else goes with a reach, "" when nothing does: the whole
// machine takes the local network away unless Settings lets it through.
func (m Model) reachAside(mode int) string {
	if mode != 3 || m.reachOff(mode) != "" || m.pref("tun.lanPolicy") == "bypass" {
		return ""
	}
	return " " + m.cat.T("tui.reach.machine.lan")
}

// reachOff is why a reach cannot be chosen now, or "".
func (m Model) reachOff(mode int) string {
	if mode != 3 || m.tunSupported {
		return ""
	}
	if m.tunReason == "" {
		return m.cat.T("tui.reach.machine.off")
	}
	return present.Line(m.tunReason)
}

// openReach opens the choice on the reach in use, and asks again whether the
// whole machine is on offer.
func (m Model) openReach() (tea.Model, tea.Cmd) {
	if m.refuse("session.setMode") {
		return m, nil
	}
	return m.pickReach("")
}

// pickReach opens the choice on the reach in use; server is the one to connect to
// once it is made, "" for none.
func (m Model) pickReach(server string) (tea.Model, tea.Cmd) {
	m.picking, m.pickCursor, m.pickKeep, m.pickFor = true, 0, false, server
	for i, mode := range reaches {
		if mode == m.mode {
			m.pickCursor = i
		}
	}
	return m, m.tunSupportCmd()
}

// WithFirstConnection says whether a server has never been connected to, so the
// first time asks what is to go through it.
func (m Model) WithFirstConnection(first bool) Model {
	m.firstTime = first
	return m
}

// picked is the reach under the cursor.
func (m Model) picked() int { return reaches[clamp(m.pickCursor, 0, len(reaches)-1)] }

// startsWith is the reach noctis starts with, as the setting has it.
func (m Model) startsWith() int {
	n, _ := strconv.Atoi(m.pref("defaultMode"))
	return n
}

// keepable reports whether the reach under the cursor can be made the one to
// start with.
func (m Model) keepable() bool {
	mode := m.picked()
	return mode != m.startsWith() && m.reachOff(mode) == ""
}

// reachKeptMsg is the outcome of storing the reach to start with.
type reachKeptMsg struct {
	mode int
	err  error
}

func (m Model) keepReachCmd(mode int) tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		return reachKeptMsg{mode, svc.SetConfig("defaultMode", strconv.Itoa(mode))}
	}
}

// reachKept says what became of the choice to keep.
func (m Model) reachKept(msg reachKeptMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.warn(m.cat.T("tui.flash.reach.keepErr", "error", present.Line(msg.err.Error())))
		return m, nil
	}
	m.say(m.cat.T("tui.flash.reach.kept", "reach", m.reachName(msg.mode)))
	return m, m.reloadCmd()
}

// reachKey drives the choice.
func (m Model) reachKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "q", "m":
		m.picking = false
	case "up", "k":
		m.pickCursor = (m.pickCursor + len(reaches) - 1) % len(reaches)
	case "down", "j":
		m.pickCursor = (m.pickCursor + 1) % len(reaches)
	case "tab":
		m.pickKeep = !m.pickKeep && m.keepable()
	case "enter", " ", "space":
		mode, keep := m.picked(), tea.Cmd(nil)
		if m.reachOff(mode) != "" {
			// The reason is on the line under the name; there is nothing to add
			// to it, and closing the list would take it away.
			return m, nil
		}
		if m.pickKeep && m.keepable() {
			keep = m.keepReachCmd(mode)
		}
		m.picking, m.firstTime = false, false
		if m.pickFor != "" {
			m.mode = mode
			next, start := m.connectTo(m.pickFor)
			return next, tea.Batch(keep, start)
		}
		next, set := m.setReach(mode)
		return next, tea.Batch(keep, set)
	}
	return m, nil
}

// setReach makes mode the reach a connection uses. A live session is stopped and
// started again in the new one, so the two never overlap (§5.8). One already on
// its way down is left to go: what follows it, if anything, takes the new reach.
func (m Model) setReach(mode int) (tea.Model, tea.Cmd) {
	if mode == m.mode {
		return m, nil
	}
	m.mode, m.firstTime = mode, false
	if m.conn != nil && !m.stopping {
		m.pendingConnect = m.connMeta.ServerID
		return m.disconnect()
	}
	if m.failStep == "tui.fail.reach" {
		m.clearFailure() // it was about the reach just left
	}
	m.say(m.cat.T("tui.flash.reach", "reach", m.reachName(mode), "covers", m.reachCovers(mode)))
	return m, nil
}

// reachLines is the choice laid out at width w. On a window too short for every
// reach's explanation only the one under the cursor is explained, and on one too
// short for that as well it is explained in brief: a list cut at the bottom would
// lose a reach and the buttons.
func (m Model) reachLines(w int) []string {
	room := m.height - 1
	if m.rich {
		room = m.height - 6 // the border, its padding, and the row of buttons
	}
	if full := append(m.reachList(w, false, true), m.reachNotes(w)...); len(full) <= room {
		return full
	}
	out := m.reachList(w, true, true)
	if len(out) > room {
		out = m.reachList(w, true, false)
	}
	if keep := m.keepLine(w); len(out)+2 <= room && keep != "" {
		out = append(out, "", keep)
	}
	return out
}

// reachList is each reach by name, and under it what it changes or why it is not
// on offer; short leaves that to the focused one, and aside adds what else goes
// with it.
func (m Model) reachList(w int, short, aside bool) []string {
	out := []string{m.paint(toneStrong, m.cat.T("tui.reach.title")), ""}
	if m.pickFor != "" && !short {
		first := m.cat.T("tui.reach.first", "server", present.Line(m.serverName(m.pickFor)))
		for _, ln := range wrapWidth(first, w) {
			out = append(out, m.paint(toneText, ln))
		}
		out = append(out, "")
	}
	for i, mode := range reaches {
		focused, off := i == m.pickCursor, m.reachOff(mode)
		mark, name := "  ", toneText
		if focused {
			mark, name = m.caretMark(), toneStrong
		}
		if off != "" {
			name = toneDim
		}
		line := m.paint(toneKey, mark) + m.paint(name, m.reachName(mode))
		if mode == m.mode && m.pickFor == "" {
			line += m.paint(toneGood, "  "+m.cat.T("tui.reach.current"))
		}
		out = append(out, line)
		if short && !focused {
			continue
		}
		note, tone := m.reachChanges(mode), toneDim
		if aside {
			note += m.reachAside(mode)
		}
		if off != "" {
			note, tone = m.cat.T("tui.reach.unavailable", "reason", off), toneWarn
		}
		for _, ln := range wrapWidth(note, w-4) {
			out = append(out, "    "+m.paint(tone, ln))
		}
		if !short {
			out = append(out, "")
		}
	}
	return out
}

// reachNotes is what follows the list: what choosing does to a live connection,
// and how long the choice holds.
func (m Model) reachNotes(w int) []string {
	var out []string
	if m.conn != nil {
		note := m.cat.T("tui.reach.reconnects", "server", present.Line(m.connMeta.Server))
		for _, ln := range wrapWidth(note, w) {
			out = append(out, m.paint(toneDim, ln))
		}
	}
	return append(out, m.keepLine(w))
}

// keepLine is whether noctis is to start with the reach under the cursor: a box
// to tick, or that it does already. The line is there for every reach, so the
// buttons stay where they are as the cursor moves.
func (m Model) keepLine(w int) string {
	switch {
	case m.picked() == m.startsWith():
		return m.paint(toneDim, present.TruncateWidth(m.cat.T("tui.reach.starts"), w))
	case !m.keepable():
		return ""
	}
	box, tone := "[ ] ", toneText
	if m.pickKeep {
		box, tone = "[x] ", toneStrong
	}
	key := m.cat.T("tui.reach.keep.key")
	text := present.TruncateWidth(box+m.cat.T("tui.reach.keep"), maxInt(w-present.Width(key)-2, 0))
	return m.paint(tone, text) + "  " + m.paint(toneKey, key)
}

// renderReach is the choice on the flat path.
func (m Model) renderReach() string {
	lines := make([]string, 0, 16)
	for _, ln := range m.reachLines(m.width - 2) {
		lines = append(lines, " "+ln)
	}
	body := fit(lines, m.height-1, m.width)
	return strings.Join(append(body, m.pad(" "+m.buttonRowFlat(m.buttons()))), "\n")
}

// caretMark is the focus marker with the space after it: a triangle that is one
// column wide everywhere, or `>` in ASCII.
func (m Model) caretMark() string {
	if m.rich {
		return "▸ "
	}
	return "> "
}
