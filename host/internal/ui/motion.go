package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// Movement (§5.14). One thing on the screen moves, the spinner, and it moves only
// while something the reader is waiting for is on its way; at rest the interface
// draws nothing. What is being waited for is always said in words beside it, with
// how long it has taken, so the animation can be switched off — the `motion`
// preference — and nothing is lost but the animation.

// spinInterval is the spinner's step: ten frames a second is smooth enough to
// read as alive and slow enough to stay cheap over a slow link.
const spinInterval = 100 * time.Millisecond

// The spinner's frames. Each is one column wide on every terminal: the braille
// block has no wide or ambiguous forms.
var (
	spinUnicode = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	spinASCII   = []string{"|", "/", "-", "\\"}
)

// spinMsg steps the spinner.
type spinMsg struct{ at time.Time }

// spinCmd schedules the next step.
func spinCmd() tea.Cmd {
	return tea.Tick(spinInterval, func(at time.Time) tea.Msg { return spinMsg{at: at} })
}

// busy reports whether anything the reader asked for is still under way.
func (m Model) busy() bool {
	return m.connecting || m.stopping || m.conn != nil && m.checkShown() == checkRunning || m.addBusy || m.tunBusy || m.refreshing != "" || len(m.pinging) > 0
}

// spinner is the current frame, or still when the interface does not animate.
func (m Model) spinner(still string) string {
	if !m.profile.Motion {
		return still
	}
	frames := spinUnicode
	if m.glyphs.ASCII() {
		frames = spinASCII
	}
	return frames[m.spin%len(frames)]
}

// kickSpinner starts the spinner when something became busy and it is not
// running. Every update passes through here, so no action has to remember to
// start it, and it stops by not asking for another step.
func (m Model) kickSpinner(cmd tea.Cmd) (tea.Model, tea.Cmd) {
	if m.spinning || !m.profile.Motion || !m.focused || !m.busy() {
		return m, cmd
	}
	m.spinning = true
	return m, tea.Batch(cmd, spinCmd())
}

// stepSpinner advances the spinner, or lets it end.
func (m Model) stepSpinner(at time.Time) (tea.Model, tea.Cmd) {
	if !m.busy() || !m.focused {
		m.spinning = false
		return m, nil
	}
	m.spin++
	m.now = at
	return m, spinCmd()
}

// busyNote is what the rule above the keybar says while a check or a refresh is
// out; "" when none is. The connection has its own place, the card.
func (m Model) busyNote() string {
	text := ""
	switch {
	case m.refreshing != "":
		text = m.cat.T("tui.note.refreshing", "name", m.refreshing)
	case len(m.pinging) > 0:
		text = m.cat.N("tui.note.checking", len(m.pinging))
	default:
		return ""
	}
	if mark := m.spinner(""); mark != "" {
		text = mark + " " + text
	}
	return text
}

// since is how long ago t was, on the model's own clock; ok is false when either
// end is unknown.
func (m Model) since(t time.Time) (time.Duration, bool) {
	if t.IsZero() || m.now.IsZero() || m.now.Before(t) {
		return 0, false
	}
	return m.now.Sub(t), true
}

// tick moves the model's clock forward.
func (m *Model) tick(at time.Time) {
	if at.After(m.now) {
		m.now = at
	}
}
