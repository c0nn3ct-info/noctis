package ui

import (
	tea "charm.land/bubbletea/v2"
)

// What a reader who is looking elsewhere is told: the state in the window's
// title, and the terminal's bell when it goes wrong.

// windowTitle is the title of the terminal's window or tab. It names no server:
// a tab is seen by everyone a screen is shared with.
func (m Model) windowTitle() string {
	key := "tui.title.idle"
	switch {
	case m.tunBlocked() || m.held != heldNone:
		key = "tui.title.blocked"
	case (m.tunEnded() || m.conn != nil && m.tunRestored) && !m.stopping:
		key = "tui.title.ended"
	case m.connecting || m.pendingConnect != "":
		key = "tui.title.connecting"
	case m.stopping:
		key = "tui.title.disconnecting"
	case m.deaf():
		key = "tui.title.deaf"
	case m.conn != nil:
		key = "tui.title.connected"
	case m.connErr != "":
		key = "tui.title.failed"
	}
	return m.cat.T(key)
}

// trouble reports that a connection asked for is not there, or carries nothing.
func (m Model) trouble() bool { return m.connErr != "" || m.deaf() || m.tunModal() }

// ring adds the bell when trouble has begun while the window is out of sight:
// once for each, and never for a reader who has it in front of them.
func (m Model) ring(was bool, cmd tea.Cmd) tea.Cmd {
	if m.focused || was || !m.trouble() {
		return cmd
	}
	return tea.Batch(cmd, tea.Raw("\a"))
}
